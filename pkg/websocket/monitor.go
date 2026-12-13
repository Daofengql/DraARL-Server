package websocket

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"draarl/internal/publicmonitor"

	"github.com/gorilla/websocket"
)

const (
	// maxMonitorWSReadLimit 匿名监听端仅允许发送极短的 JSON 控制帧（切组/心跳），
	// 限制 8KB 防止恶意大帧消耗内存。
	maxMonitorWSReadLimit int64 = 8 * 1024

	// 匿名监听控制指令令牌桶（select_board / ping 等）：允许突发 10 次、持续 2 次/秒，
	// 足够正常人工切换看板与 25s 心跳，同时防止单个匿名连接高频发送控制帧压测服务端。
	monitorControlRateBurst     = 10.0
	monitorControlRatePerSecond = 2.0
)

var (
	ErrMonitorCapacityReached = errors.New("monitor_capacity_reached")
	ErrMonitorIPLimitReached  = errors.New("monitor_ip_limit_reached")

	monitorUplinkRejected atomic.Int64

	monitorPolicyLoaderMu sync.RWMutex
	monitorPolicyLoader   = publicmonitor.LoadRuntimePolicy
)

// GetMonitorUplinkRejectedCount 返回累计被拦截的匿名监听非法上行帧/指令数量。
func GetMonitorUplinkRejectedCount() int64 {
	return monitorUplinkRejected.Load()
}

// MonitorConn 表示一条匿名只读公共实时监听大屏 WebSocket 连接。
// 与已认证 WSDevice 完全隔离：不进入 ghostsession、不写入在线设备表、禁止任何上行发送。
type MonitorConn struct {
	ID          string
	ClientIP    string
	Conn        *websocket.Conn
	ConnectTime time.Time

	boardMu    sync.RWMutex
	BoardID    string
	RxGroupIDs []int

	controlRateMu       sync.Mutex
	controlRateTokens   float64
	controlRateLastFill time.Time

	writeCh      *writeQueue
	closeCh      chan struct{}
	writeMu      sync.Mutex
	writeOnce    sync.Once
	closeOnce    sync.Once
	unregistered atomic.Bool
}

type monitorRegistry struct {
	mu             sync.RWMutex
	conns          map[string]*MonitorConn
	byIP           map[string]map[string]*MonitorConn
	groupIndex     map[int]map[string]*MonitorConn
	reservedTotal  int
	reservedByIP   map[string]int
	activeCount    atomic.Int64
	reconcileEpoch atomic.Uint64
}

func newMonitorRegistry() monitorRegistry {
	return monitorRegistry{
		conns:        make(map[string]*MonitorConn),
		byIP:         make(map[string]map[string]*MonitorConn),
		groupIndex:   make(map[int]map[string]*MonitorConn),
		reservedByIP: make(map[string]int),
	}
}

type monitorControlRequest struct {
	Type    string `json:"type"`
	BoardID string `json:"board_id"`
}

func loadMonitorPolicy(ctx context.Context) (publicmonitor.RuntimePolicy, error) {
	monitorPolicyLoaderMu.RLock()
	loader := monitorPolicyLoader
	monitorPolicyLoaderMu.RUnlock()
	if loader == nil {
		return publicmonitor.RuntimePolicy{}, nil
	}
	return loader(ctx)
}

func newMonitorID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "mon-" + time.Now().Format("20060102150405.000000000")
	}
	return "mon-" + hex.EncodeToString(raw[:])
}

func (c *MonitorConn) GetBoardID() string {
	if c == nil {
		return ""
	}
	c.boardMu.RLock()
	id := c.BoardID
	c.boardMu.RUnlock()
	return id
}

func (c *MonitorConn) GetRxGroupIDs() []int {
	if c == nil {
		return nil
	}
	c.boardMu.RLock()
	ids := append([]int(nil), c.RxGroupIDs...)
	c.boardMu.RUnlock()
	return ids
}

func (c *MonitorConn) setBoard(boardID string, groupIDs []int) {
	c.boardMu.Lock()
	c.BoardID = boardID
	c.RxGroupIDs = append([]int(nil), groupIDs...)
	c.boardMu.Unlock()
}

func (c *MonitorConn) allowControlCommand(now time.Time) bool {
	if c == nil {
		return false
	}
	c.controlRateMu.Lock()
	defer c.controlRateMu.Unlock()
	if c.controlRateLastFill.IsZero() {
		c.controlRateLastFill = now
		c.controlRateTokens = monitorControlRateBurst
	}
	if elapsed := now.Sub(c.controlRateLastFill).Seconds(); elapsed > 0 {
		c.controlRateTokens += elapsed * monitorControlRatePerSecond
		if c.controlRateTokens > monitorControlRateBurst {
			c.controlRateTokens = monitorControlRateBurst
		}
		c.controlRateLastFill = now
	}
	if c.controlRateTokens < 1 {
		return false
	}
	c.controlRateTokens--
	return true
}

func (c *MonitorConn) StartWriter() {
	c.writeOnce.Do(func() {
		queue := newWriteQueue(writeChSize)
		stop := make(chan struct{})
		c.writeMu.Lock()
		c.writeCh = queue
		c.closeCh = stop
		c.writeMu.Unlock()
		go c.writerLoop(queue, stop)
	})
}

func (c *MonitorConn) writerStopChannel() <-chan struct{} {
	if c == nil {
		return nil
	}
	c.writeMu.Lock()
	stop := c.closeCh
	c.writeMu.Unlock()
	return stop
}

func (c *MonitorConn) waitWriterDone(timeout time.Duration) {
	stop := c.writerStopChannel()
	if stop == nil {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-stop:
	case <-timer.C:
	}
}

func (c *MonitorConn) signalWriterStop(stop chan struct{}) {
	if c == nil || stop == nil {
		return
	}
	c.closeOnce.Do(func() { close(stop) })
}

func (c *MonitorConn) writerLoop(writeCh *writeQueue, closeCh <-chan struct{}) {
	defer c.finishWriter(writeCh)
	for {
		req, ok := writeCh.popWait(closeCh)
		if !ok {
			return
		}
		if req == nil || req.payload == nil {
			continue
		}
		if dropStaleVoice(req) {
			continue
		}
		if c.Conn == nil {
			req.payload.release()
			wsWritesDrained.Add(1)
			continue
		}
		deadline := wsWriteTimeout
		if req.messageType == websocket.CloseMessage {
			deadline = 2 * time.Second
		}
		if err := c.Conn.SetWriteDeadline(time.Now().Add(deadline)); err != nil {
			req.payload.release()
			wsWritesDrained.Add(1)
			return
		}
		err := c.Conn.WriteMessage(req.messageType, req.payload.data)
		req.payload.release()
		wsWritesDrained.Add(1)
		if req.messageType == websocket.CloseMessage {
			_ = c.Conn.Close()
			return
		}
		if err != nil {
			slog.Warn("monitor websocket write failed", "monitor_id", c.ID, "error", err)
			_ = c.Conn.Close()
			return
		}
	}
}

func (c *MonitorConn) finishWriter(writeCh *writeQueue) {
	c.writeMu.Lock()
	stop := c.closeCh
	if c.writeCh == writeCh {
		c.writeCh = nil
		c.closeCh = nil
	}
	c.writeMu.Unlock()
	c.signalWriterStop(stop)
	writeCh.close()
	drainWriteRequests(writeCh)
}

func (c *MonitorConn) StopWriter() {
	if c == nil {
		return
	}
	c.writeMu.Lock()
	stop := c.closeCh
	queue := c.writeCh
	c.closeCh = nil
	c.writeCh = nil
	c.writeMu.Unlock()

	if stop != nil {
		c.signalWriterStop(stop)
	}
	if queue != nil {
		queue.close()
		drainWriteRequests(queue)
	}
}

func (c *MonitorConn) AsyncWrite(messageType int, data []byte) bool {
	payload := newSharedWritePayload(data)
	accepted := c.asyncWriteShared(messageType, payload)
	payload.release()
	return accepted
}

func (c *MonitorConn) AsyncWriteBlocking(messageType int, data []byte, timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	payload := newSharedWritePayload(data)
	defer payload.release()
	c.writeMu.Lock()
	queue := c.writeCh
	stop := c.closeCh
	c.writeMu.Unlock()
	if queue == nil || payload == nil {
		return false
	}
	payload.retain()
	if queue.pushWait(&writeRequest{messageType: messageType, payload: payload, enqueuedAt: time.Now()}, timeout, stop) {
		wsWritesQueued.Add(1)
		return true
	}
	payload.release()
	wsWritesDropped.Add(1)
	return false
}

func (c *MonitorConn) asyncWriteShared(messageType int, payload *sharedWritePayload) bool {
	c.writeMu.Lock()
	queue := c.writeCh
	c.writeMu.Unlock()
	if queue == nil || payload == nil {
		wsWritesDropped.Add(1)
		return false
	}
	payload.retain()
	request := &writeRequest{messageType: messageType, payload: payload, enqueuedAt: time.Now()}
	accepted, evicted := queue.tryPush(request, isVoiceWriteRequest(request))
	if accepted {
		wsWritesQueued.Add(1)
		if evicted != nil && evicted.payload != nil {
			evicted.payload.release()
			wsWritesEvicted.Add(1)
			wsWritesDrained.Add(1)
		}
		return true
	}
	payload.release()
	wsWritesDropped.Add(1)
	return false
}

// pushControlShared 以非阻塞方式优先入队文本控制帧：队列满时淘汰最旧的语音帧，
// 保证 Reconcile / config_changed 永远不会因慢客户端而阻塞管理端 HTTP 处理器。
func (c *MonitorConn) pushControlShared(payload *sharedWritePayload) bool {
	if c == nil || payload == nil {
		return false
	}
	c.writeMu.Lock()
	queue := c.writeCh
	c.writeMu.Unlock()
	if queue == nil {
		wsWritesDropped.Add(1)
		return false
	}
	payload.retain()
	request := &writeRequest{messageType: websocket.TextMessage, payload: payload, enqueuedAt: time.Now()}
	accepted, evicted := queue.tryPush(request, true)
	if accepted {
		wsWritesQueued.Add(1)
		if evicted != nil && evicted.payload != nil {
			evicted.payload.release()
			wsWritesEvicted.Add(1)
			wsWritesDrained.Add(1)
		}
		return true
	}
	payload.release()
	wsWritesDropped.Add(1)
	return false
}

// pushClosePriority 清空队列中的语音帧并立即压入 CloseMessage，
// 确保断连原因通过 writerLoop 串行送达客户端而不产生并发写冲突。
func (c *MonitorConn) pushClosePriority(code int, reason string) bool {
	c.writeMu.Lock()
	queue := c.writeCh
	c.writeMu.Unlock()
	if queue == nil {
		return false
	}
	payload := newSharedWritePayload(websocket.FormatCloseMessage(code, reason))
	req := &writeRequest{
		messageType: websocket.CloseMessage,
		payload:     payload,
		enqueuedAt:  time.Now(),
	}
	queue.mu.Lock()
	if queue.closed {
		queue.mu.Unlock()
		payload.release()
		return false
	}
	// 丢弃排队中的语音帧，优先发送关闭控制帧。
	oldLen := len(queue.items)
	kept := queue.items[:0]
	for _, item := range queue.items {
		if isVoiceWriteRequest(item) {
			if item.payload != nil {
				item.payload.release()
				wsWritesDrained.Add(1)
			}
			continue
		}
		kept = append(kept, item)
	}
	clear(queue.items[len(kept):oldLen])
	if len(kept) >= queue.capacity {
		evicted := kept[0]
		copy(kept, kept[1:])
		kept[len(kept)-1] = nil
		kept = kept[:len(kept)-1]
		if evicted != nil && evicted.payload != nil {
			evicted.payload.release()
			wsWritesDrained.Add(1)
		}
	}
	queue.items = kept
	queue.rewindIfNeededLocked()
	queue.items = append(queue.items, req)
	queue.mu.Unlock()
	wsWritesQueued.Add(1)
	queue.signal()
	return true
}

func marshalBoardUpdatedPayload(boardID string, groupIDs []int) ([]byte, error) {
	if groupIDs == nil {
		groupIDs = []int{}
	}
	return json.Marshal(map[string]interface{}{
		"type": "board_updated",
		"data": map[string]interface{}{
			"board_id":  boardID,
			"group_ids": groupIDs,
		},
	})
}

func (c *MonitorConn) WritePing() bool {
	return c.AsyncWrite(websocket.PingMessage, []byte{})
}

func (c *MonitorConn) SendBoardUpdated(boardID string, groupIDs []int) {
	if c == nil {
		return
	}
	payloadBytes, err := marshalBoardUpdatedPayload(boardID, groupIDs)
	if err != nil {
		return
	}
	payload := newSharedWritePayload(payloadBytes)
	defer payload.release()
	if !c.pushControlShared(payload) {
		slog.Warn("monitor websocket board_updated queue failed", "monitor_id", c.ID)
	}
}

func (c *MonitorConn) SendControlError(code, message string) {
	if c == nil {
		return
	}
	payloadBytes, err := json.Marshal(map[string]interface{}{
		"type":    "error",
		"error":   code,
		"message": message,
	})
	if err != nil {
		return
	}
	payload := newSharedWritePayload(payloadBytes)
	defer payload.release()
	_ = c.pushControlShared(payload)
}

func (c *MonitorConn) SendPong() {
	if c == nil {
		return
	}
	payload := newSharedWritePayload([]byte(`{"type":"pong"}`))
	defer payload.release()
	_ = c.pushControlShared(payload)
}

// ==========================================
// WSConnectionManager 匿名监听连接池管理
// ==========================================

func (m *WSConnectionManager) GetMonitorCount() int {
	if m == nil {
		return 0
	}
	return int(m.monitor.activeCount.Load())
}

func (m *WSConnectionManager) GetMonitorCountByIP(clientIP string) int {
	if m == nil {
		return 0
	}
	m.monitor.mu.RLock()
	defer m.monitor.mu.RUnlock()
	return len(m.monitor.byIP[clientIP])
}

// BumpMonitorPolicyEpoch 递增策略纪元，确保并发握手中的匿名连接在注册后能感知最新策略变更。
func (m *WSConnectionManager) BumpMonitorPolicyEpoch() {
	if m == nil {
		return
	}
	m.monitor.reconcileEpoch.Add(1)
}

// NotifyMonitorConfigChanged 广播轻量控制通知，提示在线匿名监听大屏刷新看板元数据
// （如虚拟互联拓扑变更或公开群组名称修改）。
func (m *WSConnectionManager) NotifyMonitorConfigChanged() {
	if m == nil || m.monitor.activeCount.Load() == 0 {
		return
	}
	m.monitor.mu.RLock()
	conns := make([]*MonitorConn, 0, len(m.monitor.conns))
	for _, mc := range m.monitor.conns {
		if mc != nil && !mc.unregistered.Load() {
			conns = append(conns, mc)
		}
	}
	m.monitor.mu.RUnlock()
	if len(conns) == 0 {
		return
	}
	payload := newSharedWritePayload([]byte(`{"type":"config_changed"}`))
	defer payload.release()
	for _, mc := range conns {
		_ = mc.pushControlShared(payload)
	}
}

type monitorSlotReservation struct {
	manager  *WSConnectionManager
	clientIP string
	once     sync.Once
}

func (r *monitorSlotReservation) release() {
	if r == nil || r.manager == nil {
		return
	}
	r.once.Do(func() {
		m := r.manager
		m.monitor.mu.Lock()
		if m.monitor.reservedTotal > 0 {
			m.monitor.reservedTotal--
		}
		if cur := m.monitor.reservedByIP[r.clientIP]; cur <= 1 {
			delete(m.monitor.reservedByIP, r.clientIP)
		} else {
			m.monitor.reservedByIP[r.clientIP] = cur - 1
		}
		m.monitor.mu.Unlock()
	})
}

func (m *WSConnectionManager) reserveMonitorSlot(clientIP string, maxConnections, maxPerIP int) (*monitorSlotReservation, error) {
	m.monitor.mu.Lock()
	defer m.monitor.mu.Unlock()

	totalMonitors := len(m.monitor.conns) + m.monitor.reservedTotal
	if m.GetTotalCount()+totalMonitors >= maxWSConnections || totalMonitors >= maxConnections {
		return nil, ErrMonitorCapacityReached
	}
	ipMonitors := len(m.monitor.byIP[clientIP]) + m.monitor.reservedByIP[clientIP]
	if ipMonitors >= maxPerIP {
		return nil, ErrMonitorIPLimitReached
	}

	m.monitor.reservedTotal++
	m.monitor.reservedByIP[clientIP]++
	return &monitorSlotReservation{manager: m, clientIP: clientIP}, nil
}

func (m *WSConnectionManager) registerMonitorConnLocked(mc *MonitorConn) {
	m.monitor.conns[mc.ID] = mc
	if m.monitor.byIP[mc.ClientIP] == nil {
		m.monitor.byIP[mc.ClientIP] = make(map[string]*MonitorConn)
	}
	m.monitor.byIP[mc.ClientIP][mc.ID] = mc
	for _, groupID := range mc.GetRxGroupIDs() {
		if m.monitor.groupIndex[groupID] == nil {
			m.monitor.groupIndex[groupID] = make(map[string]*MonitorConn)
		}
		m.monitor.groupIndex[groupID][mc.ID] = mc
	}
	m.monitor.activeCount.Store(int64(len(m.monitor.conns)))
}

// RegisterMonitorConn 将已完成握手的匿名监听连接注册到监听池（若传入预留槽则原子转正）。
func (m *WSConnectionManager) RegisterMonitorConn(mc *MonitorConn, reservation *monitorSlotReservation) {
	if m == nil || mc == nil {
		return
	}
	if mc.ID == "" {
		mc.ID = newMonitorID()
	}
	if mc.ConnectTime.IsZero() {
		mc.ConnectTime = time.Now()
	}
	m.monitor.mu.Lock()
	if reservation != nil {
		reservation.once.Do(func() {
			if m.monitor.reservedTotal > 0 {
				m.monitor.reservedTotal--
			}
			if cur := m.monitor.reservedByIP[reservation.clientIP]; cur <= 1 {
				delete(m.monitor.reservedByIP, reservation.clientIP)
			} else {
				m.monitor.reservedByIP[reservation.clientIP] = cur - 1
			}
		})
	}
	m.registerMonitorConnLocked(mc)
	m.monitor.mu.Unlock()
}

// UnregisterMonitorConn 幂等注销匿名监听连接并清理群组与 IP 索引。
func (m *WSConnectionManager) UnregisterMonitorConn(mc *MonitorConn) {
	if m == nil || mc == nil || !mc.unregistered.CompareAndSwap(false, true) {
		return
	}
	m.monitor.mu.Lock()
	m.unregisterMonitorConnLocked(mc)
	m.monitor.mu.Unlock()
}

func (m *WSConnectionManager) unregisterMonitorConnLocked(mc *MonitorConn) {
	if existing, ok := m.monitor.conns[mc.ID]; ok && existing == mc {
		delete(m.monitor.conns, mc.ID)
	}
	if ipSet := m.monitor.byIP[mc.ClientIP]; ipSet != nil {
		delete(ipSet, mc.ID)
		if len(ipSet) == 0 {
			delete(m.monitor.byIP, mc.ClientIP)
		}
	}
	for _, groupID := range mc.GetRxGroupIDs() {
		if groupSet := m.monitor.groupIndex[groupID]; groupSet != nil {
			delete(groupSet, mc.ID)
			if len(groupSet) == 0 {
				delete(m.monitor.groupIndex, groupID)
			}
		}
	}
	m.monitor.activeCount.Store(int64(len(m.monitor.conns)))
}

// UpdateMonitorBoard 原子切换匿名监听连接的二次分组与订阅群组索引。
func (m *WSConnectionManager) UpdateMonitorBoard(mc *MonitorConn, boardID string, groupIDs []int) bool {
	if m == nil || mc == nil {
		return false
	}
	m.monitor.mu.Lock()
	if existing, ok := m.monitor.conns[mc.ID]; !ok || existing != mc {
		m.monitor.mu.Unlock()
		return false
	}
	oldGroups := mc.GetRxGroupIDs()
	for _, gid := range oldGroups {
		if groupSet := m.monitor.groupIndex[gid]; groupSet != nil {
			delete(groupSet, mc.ID)
			if len(groupSet) == 0 {
				delete(m.monitor.groupIndex, gid)
			}
		}
	}
	mc.setBoard(boardID, groupIDs)
	for _, gid := range groupIDs {
		if m.monitor.groupIndex[gid] == nil {
			m.monitor.groupIndex[gid] = make(map[string]*MonitorConn)
		}
		m.monitor.groupIndex[gid][mc.ID] = mc
	}
	m.monitor.mu.Unlock()
	return true
}

// GetMonitorConnsByGroup 返回订阅了指定群组的所有匿名监听连接快照。
func (m *WSConnectionManager) GetMonitorConnsByGroup(groupID int) []*MonitorConn {
	if m == nil || m.monitor.activeCount.Load() == 0 {
		return nil
	}
	m.monitor.mu.RLock()
	groupSet := m.monitor.groupIndex[groupID]
	if len(groupSet) == 0 {
		m.monitor.mu.RUnlock()
		return nil
	}
	result := make([]*MonitorConn, 0, len(groupSet))
	for _, mc := range groupSet {
		if mc != nil && !mc.unregistered.Load() {
			result = append(result, mc)
		}
	}
	m.monitor.mu.RUnlock()
	return result
}

func (m *WSConnectionManager) disconnectMonitorConn(mc *MonitorConn, closeCode int, reason string) {
	if m == nil || mc == nil {
		return
	}
	m.UnregisterMonitorConn(mc)
	if mc.Conn == nil {
		mc.StopWriter()
		return
	}
	if !mc.pushClosePriority(closeCode, reason) {
		mc.StopWriter()
		_ = mc.Conn.Close()
	}
}

// ReconcileMonitorConnections 根据最新配置和有效公开群组策略实时校验、裁剪或断开匿名监听连接。
// 场景：管理员关闭总开关、缩减白名单/并发上限，或某公开群组被改为私有/停用/删除。
func (m *WSConnectionManager) ReconcileMonitorConnections(policy publicmonitor.RuntimePolicy) {
	m.reconcileMonitorConnections(policy, false)
}

// ReconcileAndNotifyMonitorConnections 在执行成员与容量裁剪的同时，向未发生当前看板群组变更的
// 存续连接广播轻量 config_changed 通知，使看板增删、改名或跨看板调整能实时同步到所有大屏。
func (m *WSConnectionManager) ReconcileAndNotifyMonitorConnections(policy publicmonitor.RuntimePolicy) {
	m.reconcileMonitorConnections(policy, true)
}

func (m *WSConnectionManager) reconcileMonitorConnections(policy publicmonitor.RuntimePolicy, notifySurvivingMetadata bool) {
	if m == nil {
		return
	}
	m.monitor.reconcileEpoch.Add(1)
	if m.monitor.activeCount.Load() == 0 {
		return
	}

	type closeTask struct {
		conn   *MonitorConn
		code   int
		reason string
	}
	type updateTask struct {
		conn     *MonitorConn
		boardID  string
		groupIDs []int
	}

	var toClose []closeTask
	var toNotify []updateTask
	var toNotifyMetadata []*MonitorConn

	m.monitor.mu.Lock()
	if !policy.Enabled || len(policy.Boards) == 0 {
		reason := "monitor_disabled"
		if policy.Enabled && len(policy.Boards) == 0 {
			reason = "board_unavailable"
		}
		for _, mc := range m.monitor.conns {
			if mc != nil && mc.unregistered.CompareAndSwap(false, true) {
				toClose = append(toClose, closeTask{conn: mc, code: websocket.ClosePolicyViolation, reason: reason})
			}
		}
		m.monitor.conns = make(map[string]*MonitorConn)
		m.monitor.byIP = make(map[string]map[string]*MonitorConn)
		m.monitor.groupIndex = make(map[int]map[string]*MonitorConn)
		m.monitor.activeCount.Store(0)
		m.monitor.mu.Unlock()
		for _, task := range toClose {
			if task.conn.Conn == nil {
				task.conn.StopWriter()
				continue
			}
			if !task.conn.pushClosePriority(task.code, task.reason) {
				task.conn.StopWriter()
				_ = task.conn.Conn.Close()
			}
		}
		return
	}

	boardMap := make(map[string]publicmonitor.RuntimeBoard, len(policy.Boards))
	for _, b := range policy.Boards {
		boardMap[b.ID] = b
	}

	var updatedConnIDs map[string]struct{}
	// 1. 先移除当前 board 已被删除或变空的连接，并同步仍在有效 board 中但群组集合发生变化的连接。
	for _, mc := range m.monitor.conns {
		if mc == nil {
			continue
		}
		board, ok := boardMap[mc.GetBoardID()]
		if !ok || len(board.GroupIDs) == 0 {
			if mc.unregistered.CompareAndSwap(false, true) {
				m.unregisterMonitorConnLocked(mc)
				toClose = append(toClose, closeTask{conn: mc, code: websocket.ClosePolicyViolation, reason: "board_unavailable"})
			}
			continue
		}
		oldGroups := mc.GetRxGroupIDs()
		if !slices.Equal(oldGroups, board.GroupIDs) {
			for _, gid := range oldGroups {
				if groupSet := m.monitor.groupIndex[gid]; groupSet != nil {
					delete(groupSet, mc.ID)
					if len(groupSet) == 0 {
						delete(m.monitor.groupIndex, gid)
					}
				}
			}
			mc.setBoard(board.ID, board.GroupIDs)
			for _, gid := range board.GroupIDs {
				if m.monitor.groupIndex[gid] == nil {
					m.monitor.groupIndex[gid] = make(map[string]*MonitorConn)
				}
				m.monitor.groupIndex[gid][mc.ID] = mc
			}
			if updatedConnIDs == nil {
				updatedConnIDs = make(map[string]struct{})
			}
			updatedConnIDs[mc.ID] = struct{}{}
			toNotify = append(toNotify, updateTask{
				conn:     mc,
				boardID:  board.ID,
				groupIDs: append([]int(nil), board.GroupIDs...),
			})
		}
	}

	// 2. 裁剪超过单 IP 上限的连接（保留较早建立的连接，断开最新超出部分）。
	if policy.MaxConnectionsPerIP > 0 {
		for _, ipSet := range m.monitor.byIP {
			if len(ipSet) <= policy.MaxConnectionsPerIP {
				continue
			}
			list := make([]*MonitorConn, 0, len(ipSet))
			for _, mc := range ipSet {
				list = append(list, mc)
			}
			sortMonitorConnsOldestFirst(list)
			for _, excess := range list[policy.MaxConnectionsPerIP:] {
				if excess != nil && excess.unregistered.CompareAndSwap(false, true) {
					m.unregisterMonitorConnLocked(excess)
					toClose = append(toClose, closeTask{conn: excess, code: websocket.ClosePolicyViolation, reason: "monitor_ip_limit_reached"})
				}
			}
		}
	}

	// 3. 裁剪超过全局上限的连接。
	if policy.MaxConnections > 0 && len(m.monitor.conns) > policy.MaxConnections {
		list := make([]*MonitorConn, 0, len(m.monitor.conns))
		for _, mc := range m.monitor.conns {
			list = append(list, mc)
		}
		sortMonitorConnsOldestFirst(list)
		for _, excess := range list[policy.MaxConnections:] {
			if excess != nil && excess.unregistered.CompareAndSwap(false, true) {
				m.unregisterMonitorConnLocked(excess)
				toClose = append(toClose, closeTask{conn: excess, code: websocket.ClosePolicyViolation, reason: "monitor_capacity_reached"})
			}
		}
	}

	if notifySurvivingMetadata && len(m.monitor.conns) > 0 {
		toNotifyMetadata = make([]*MonitorConn, 0, len(m.monitor.conns))
		for _, mc := range m.monitor.conns {
			if mc == nil || mc.unregistered.Load() {
				continue
			}
			if _, alreadyUpdated := updatedConnIDs[mc.ID]; alreadyUpdated {
				continue
			}
			toNotifyMetadata = append(toNotifyMetadata, mc)
		}
	}
	m.monitor.mu.Unlock()

	for _, task := range toClose {
		if task.conn.Conn == nil {
			task.conn.StopWriter()
			continue
		}
		if !task.conn.pushClosePriority(task.code, task.reason) {
			task.conn.StopWriter()
			_ = task.conn.Conn.Close()
		}
	}
	if len(toNotify) > 0 {
		sharedByBoard := make(map[string]*sharedWritePayload)
		defer func() {
			for _, payload := range sharedByBoard {
				payload.release()
			}
		}()
		for _, task := range toNotify {
			if task.conn.unregistered.Load() {
				continue
			}
			payload, exists := sharedByBoard[task.boardID]
			if !exists {
				raw, err := marshalBoardUpdatedPayload(task.boardID, task.groupIDs)
				if err != nil {
					continue
				}
				payload = newSharedWritePayload(raw)
				sharedByBoard[task.boardID] = payload
			}
			if !task.conn.pushControlShared(payload) {
				slog.Warn("monitor websocket board_updated queue failed", "monitor_id", task.conn.ID)
			}
		}
	}
	if len(toNotifyMetadata) > 0 {
		configPayload := newSharedWritePayload([]byte(`{"type":"config_changed"}`))
		defer configPayload.release()
		for _, mc := range toNotifyMetadata {
			if mc.unregistered.Load() {
				continue
			}
			if !mc.pushControlShared(configPayload) {
				slog.Warn("monitor websocket config_changed queue failed", "monitor_id", mc.ID)
			}
		}
	}
}

func sortMonitorConnsOldestFirst(list []*MonitorConn) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].ConnectTime.Equal(list[j].ConnectTime) {
			return list[i].ID < list[j].ID
		}
		return list[i].ConnectTime.Before(list[j].ConnectTime)
	})
}

// ==========================================
// /ws/monitor HTTP 握手与只读消息循环
// ==========================================

func writeMonitorJSONError(w http.ResponseWriter, status int, errCode, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"code":    status,
		"error":   errCode,
		"message": message,
	})
}

func normalizeMonitorClientIP(clientIP string, r *http.Request) string {
	clientIP = strings.TrimSpace(clientIP)
	if clientIP != "" {
		return clientIP
	}
	if r != nil {
		if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil && host != "" {
			return host
		}
		return strings.TrimSpace(r.RemoteAddr)
	}
	return "unknown"
}

// HandleMonitorWebSocket 处理公共实时监听大屏的匿名只读 WebSocket 连接（/ws/monitor）。
func HandleMonitorWebSocket(w http.ResponseWriter, r *http.Request, clientIP string) {
	handleMonitorWebSocketWithManager(w, r, clientIP, GlobalManager)
}

func handleMonitorWebSocketWithManager(w http.ResponseWriter, r *http.Request, clientIP string, manager *WSConnectionManager) {
	epochBefore := manager.monitor.reconcileEpoch.Load()
	policy, err := loadMonitorPolicy(r.Context())
	if err != nil {
		slog.Warn("public monitor policy load failed", "error", err)
		writeMonitorJSONError(w, http.StatusServiceUnavailable, "monitor_unavailable", "监听大屏配置加载失败，请稍后重试")
		return
	}
	if !policy.Enabled {
		writeMonitorJSONError(w, http.StatusForbidden, "monitor_disabled", "公共实时监听大屏未开启")
		return
	}

	// 严禁接受客户端任意 group_ids；所有订阅频道完全由服务端根据 board_id 从白名单看板解析。
	board, ok := policy.ResolveInitialBoard(r.URL.Query().Get("board_id"))
	if !ok || len(board.GroupIDs) == 0 {
		writeMonitorJSONError(w, http.StatusForbidden, "monitor_no_boards", "公共实时监听大屏尚未配置可用频道")
		return
	}

	resolvedIP := normalizeMonitorClientIP(clientIP, r)
	reservation, err := manager.reserveMonitorSlot(resolvedIP, policy.MaxConnections, policy.MaxConnectionsPerIP)
	if err != nil {
		if errors.Is(err, ErrMonitorIPLimitReached) {
			writeMonitorJSONError(w, http.StatusTooManyRequests, "monitor_ip_limit_reached", "当前 IP 并发监听连接数已达上限")
			return
		}
		writeMonitorJSONError(w, http.StatusServiceUnavailable, "monitor_capacity_reached", "当前匿名监听连接数已达上限，请稍后再试")
		return
	}
	defer reservation.release()

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Warn("monitor websocket upgrade failed", "client_ip", resolvedIP, "error", err)
		return
	}
	conn.SetReadLimit(maxMonitorWSReadLimit)

	mc := &MonitorConn{
		ID:          newMonitorID(),
		ClientIP:    resolvedIP,
		Conn:        conn,
		ConnectTime: time.Now(),
		BoardID:     board.ID,
		RxGroupIDs:  append([]int(nil), board.GroupIDs...),
	}
	manager.RegisterMonitorConn(mc, reservation)
	mc.StartWriter()

	// 若在握手窗口期间管理员修改了大屏开关、白名单或并发上限，注册后立即按最新策略收敛，消除 TOCTOU 竞争。
	if manager.monitor.reconcileEpoch.Load() != epochBefore {
		if latestPolicy, reloadErr := loadMonitorPolicy(r.Context()); reloadErr == nil {
			manager.ReconcileMonitorConnections(latestPolicy)
			if mc.unregistered.Load() {
				mc.waitWriterDone(500 * time.Millisecond)
				mc.StopWriter()
				_ = conn.Close()
				return
			}
		}
	}

	mc.SendBoardUpdated(mc.GetBoardID(), mc.GetRxGroupIDs())
	go startMonitorPingPong(mc)

	handleMonitorConnection(mc, manager)
}

func startMonitorPingPong(mc *MonitorConn) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	stop := mc.writerStopChannel()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if !mc.WritePing() {
				if mc.Conn != nil {
					_ = mc.Conn.Close()
				}
				return
			}
		}
	}
}

func handleMonitorConnection(mc *MonitorConn, manager *WSConnectionManager) {
	defer func() {
		manager.UnregisterMonitorConn(mc)
		mc.StopWriter()
		if mc.Conn != nil {
			_ = mc.Conn.Close()
		}
	}()

	mc.Conn.SetPongHandler(func(string) error {
		_ = mc.Conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
		return nil
	})
	_ = mc.Conn.SetReadDeadline(time.Now().Add(wsReadTimeout))

	for {
		messageType, data, err := mc.Conn.ReadMessage()
		if err != nil {
			break
		}
		_ = mc.Conn.SetReadDeadline(time.Now().Add(wsReadTimeout))

		switch messageType {
		case websocket.BinaryMessage:
			// 匿名监听连接严禁上行发送任何二进制语音/文本/协议帧：计数并立即按协议违规关闭。
			monitorUplinkRejected.Add(1)
			slog.Warn("public monitor rejected binary uplink frame", "monitor_id", mc.ID, "client_ip", mc.ClientIP, "bytes", len(data))
			manager.disconnectMonitorConn(mc, websocket.ClosePolicyViolation, "read_only_monitor")
			mc.waitWriterDone(500 * time.Millisecond)
			return

		case websocket.TextMessage:
			if !mc.allowControlCommand(time.Now()) {
				mc.SendControlError("rate_limited", "操作过于频繁，请稍后再试")
				continue
			}
			var req monitorControlRequest
			if err := json.Unmarshal(data, &req); err != nil {
				mc.SendControlError("invalid_control_message", "无效的控制消息格式")
				continue
			}
			switch strings.TrimSpace(req.Type) {
			case "ping":
				mc.SendPong()
			case "select_board":
				policy, err := loadMonitorPolicy(context.Background())
				if err != nil {
					mc.SendControlError("monitor_unavailable", "读取监听分组失败，请稍后重试")
					continue
				}
				if !policy.Enabled {
					manager.disconnectMonitorConn(mc, websocket.ClosePolicyViolation, "monitor_disabled")
					mc.waitWriterDone(500 * time.Millisecond)
					return
				}
				board, ok := policy.FindBoard(req.BoardID)
				if !ok || len(board.GroupIDs) == 0 {
					mc.SendControlError("board_not_found", "目标监听分组不存在或已不可用")
					continue
				}
				if manager.UpdateMonitorBoard(mc, board.ID, board.GroupIDs) {
					mc.SendBoardUpdated(board.ID, board.GroupIDs)
				}
			default:
				monitorUplinkRejected.Add(1)
				mc.SendControlError("unsupported_command", "匿名监听连接仅支持切换监听分组")
			}
		}
	}
}
