package websocket

import (
	"fmt"
	"log"
	"log/slog"
	"time"

	"draarl/internal/groupaccess"
	"draarl/internal/interfaces"
	"draarl/internal/protocol"
	"draarl/internal/udphub"

	"github.com/gorilla/websocket"
)

// WSManagerAdapter WebSocket 管理器适配器
// 实现 interfaces.WSManagerInterface 接口
type WSManagerAdapter struct {
	manager *WSConnectionManager
}

// GetDevicesByGroup 获取指定群组的设备列表
func (a *WSManagerAdapter) GetDevicesByGroup(groupID int) []interfaces.WSDeviceInterface {
	devices := a.manager.GetDevicesByGroup(groupID)
	result := make([]interfaces.WSDeviceInterface, len(devices))
	for i, d := range devices {
		result[i] = d
	}
	return result
}

// BroadcastToGroups 为整次广播只复制一份 payload，各连接队列共享只读引用。
func (a *WSManagerAdapter) BroadcastToGroups(groupIDs []int, data []byte, messageType int, filter interfaces.WSBroadcastFilter) (sent, dropped int) {
	if a == nil || a.manager == nil || len(groupIDs) == 0 || len(data) == 0 {
		return 0, 0
	}
	var basePayload *sharedWritePayload
	var sourcePayload *sharedWritePayload
	defer func() {
		if basePayload != nil {
			basePayload.release()
		}
		if sourcePayload != nil {
			sourcePayload.release()
		}
	}()
	var seenSessions map[string]struct{}
	dedupSessions := len(groupIDs) > 1
	for _, groupID := range groupIDs {
		for _, device := range a.manager.GetDevicesByGroup(groupID) {
			if device == nil {
				continue
			}
			rxGroupIDs := device.GetRxGroupIDs()
			if len(rxGroupIDs) == 0 {
				rxGroupIDs = []int{device.GetGroupID()}
			}
			if !groupaccess.CanReceiveRoute(device.IsDisabledRecv(), rxGroupIDs, groupID) {
				continue
			}
			if filter.ExcludeDeviceID != 0 && !device.IsGhost() && device.GetDeviceID() == filter.ExcludeDeviceID {
				continue
			}
			if filter.ExcludeSessionID != "" && device.SessionID == filter.ExcludeSessionID {
				continue
			}
			if filter.ExcludeUserID != 0 && device.IsGhost() &&
				device.UserID == filter.ExcludeUserID && device.SSID == filter.ExcludeSSID {
				continue
			}
			wsFanoutCandidates.Add(1)
			if dedupSessions {
				sessionKey := device.SessionID
				if sessionKey == "" {
					sessionKey = fmt.Sprintf("%p", device)
				}
				if seenSessions == nil {
					seenSessions = make(map[string]struct{})
				}
				if _, duplicate := seenSessions[sessionKey]; duplicate {
					wsFanoutDeduplicated.Add(1)
					continue
				}
				seenSessions[sessionKey] = struct{}{}
			}
			var payload *sharedWritePayload
			if filter.SourceGroupID > 0 {
				if sourcePayload == nil {
					if enriched, ok := protocol.WithSourceGroupID(data, filter.SourceGroupID); ok {
						sourcePayload = newSharedWritePayload(enriched)
					}
				}
				if sourcePayload != nil {
					payload = sourcePayload
				}
			}
			if payload == nil {
				if basePayload == nil {
					basePayload = newSharedWritePayload(data)
				}
				payload = basePayload
			}
			if device.asyncWriteShared(messageType, payload) {
				sent++
				wsFanoutSent.Add(1)
			} else {
				dropped++
				wsFanoutDropped.Add(1)
			}
		}
	}
	if messageType == websocket.BinaryMessage && len(data) >= protocol.DraARLv1HeaderSize && data[48] == protocol.DraARLTypeOpus16K {
		sourceGroupID := filter.SourceGroupID
		if sourceGroupID <= 0 && len(groupIDs) > 0 {
			sourceGroupID = groupIDs[0]
		}
		monitorSent, monitorDropped := a.broadcastVoiceToMonitors(groupIDs, data, sourceGroupID)
		sent += monitorSent
		dropped += monitorDropped
	}
	return sent, dropped
}

// broadcastVoiceToMonitors 仅向订阅目标群组的匿名公共监听大屏连接扇出 Type 5 脱敏语音帧。
// 同一次广播只构造 1 份清除了 Username/DevicePassword 的 sharedWritePayload，
// 且按连接 ID 去重（多组互联同时在看板内时只下发 1 帧）。
func (a *WSManagerAdapter) broadcastVoiceToMonitors(groupIDs []int, data []byte, sourceGroupID int) (sent, dropped int) {
	if a == nil || a.manager == nil || a.manager.GetMonitorCount() == 0 || sourceGroupID <= 0 {
		return 0, 0
	}
	var sanitizedPayload *sharedWritePayload
	defer func() {
		if sanitizedPayload != nil {
			sanitizedPayload.release()
		}
	}()

	var seenMonitors map[string]struct{}
	dedupMonitors := len(groupIDs) > 1
	for _, groupID := range groupIDs {
		for _, mc := range a.manager.GetMonitorConnsByGroup(groupID) {
			if mc == nil {
				continue
			}
			wsFanoutCandidates.Add(1)
			if dedupMonitors {
				if seenMonitors == nil {
					seenMonitors = make(map[string]struct{})
				}
				if _, duplicate := seenMonitors[mc.ID]; duplicate {
					wsFanoutDeduplicated.Add(1)
					continue
				}
				seenMonitors[mc.ID] = struct{}{}
			}

			if sanitizedPayload == nil {
				sanitized, ok := protocol.SanitizeForPublicMonitor(data, sourceGroupID)
				if !ok {
					return sent, dropped
				}
				sanitizedPayload = newSharedWritePayload(sanitized)
			}
			if mc.asyncWriteShared(websocket.BinaryMessage, sanitizedPayload) {
				sent++
				wsFanoutSent.Add(1)
			} else {
				dropped++
				wsFanoutDropped.Add(1)
			}
		}
	}
	return sent, dropped
}

func (a *WSManagerAdapter) RevokeInterconnectSession(ownerID int, ssid byte, sessionID, sessionEpoch uint64) bool {
	if a == nil || a.manager == nil || ownerID <= 0 || sessionID == 0 {
		return false
	}
	for _, device := range a.manager.GetAllOnlineDevices() {
		if device == nil || device.UserID != ownerID || device.SSID != ssid {
			continue
		}
		currentID, currentEpoch := device.GetInterconnectSession()
		if currentID != sessionID || currentEpoch != sessionEpoch {
			continue
		}
		device.SetInterconnectSession(0, 0)
		if device.Conn != nil {
			_ = device.Conn.Close()
		}
		return true
	}
	return false
}

func (a *WSManagerAdapter) GetDeliveryStats() map[string]int64 {
	return getWSDeliveryStats()
}

// GetOnlineCount 获取在线设备数量
func (a *WSManagerAdapter) GetOnlineCount() (normalCount, ghostCount int) {
	ghostCount = a.manager.GetOnlineCount()
	return 0, ghostCount
}

// 确保 WSManagerAdapter 实现 WSManagerInterface
var _ interfaces.WSManagerInterface = (*WSManagerAdapter)(nil)

// 确保 WSDevice 实现 WSDeviceInterface
var _ interfaces.WSDeviceInterface = (*WSDevice)(nil)

// GetDeviceID 获取设备 ID（实现 WSDeviceInterface）
func (d *WSDevice) GetDeviceID() int {
	return -d.UserID // 幽灵设备使用负数 ID
}

// startHeartbeatChecker 启动心跳检查器
func startHeartbeatChecker() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		// 检查所有幽灵设备的心跳超时
		devices := GlobalManager.GetAllOnlineDevices()
		for _, device := range devices {
			if time.Since(device.GetLastPacketTime()) > GlobalManager.HeartbeatTimeout {
				log.Printf("[WS] Ghost device heartbeat timeout: %s", device.GetIdentifier())
				_ = device.Conn.Close()
			}
		}
	}
}

// startStatsReporter 启动统计报告器
func startStatsReporter() {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		ghostCount := GlobalManager.GetOnlineCount()
		totalConns := GlobalManager.GetTotalCount()
		monitorConns := GlobalManager.GetMonitorCount()
		log.Printf("[WS-STATS] Ghost devices: %d, Total connections: %d, Monitor connections: %d", ghostCount, totalConns, monitorConns)
	}
}

// handlePacket 处理数据包
func handlePacket(device *WSDevice, packet *WSPacket, rawData []byte) {
	switch packet.Type {
	case protocol.DraARLTypeHeartbeat:
		handleHeartbeat(device, packet)
	case protocol.DraARLTypeOpus16K:
		handleVoice(device, packet, rawData)
	case protocol.DraARLTypeTextMessage:
		handleTextMessage(device, packet)
	default:
		slog.Warn("unknown WebSocket packet type", "packet_type", packet.Type, "device_id", device.GetIdentifier())
	}
}

// handleHeartbeat 处理心跳包
func handleHeartbeat(device *WSDevice, packet *WSPacket) {
	// 回填呼号（通过异步通道发送，避免写锁竞争）
	response := EncodeHeartbeatResponse(packet, device.GetCallSign())
	if !device.AsyncWrite(websocket.BinaryMessage, response) {
		slog.Warn("WebSocket heartbeat response queue unavailable", "device_id", device.GetIdentifier())
	}
}

// handleVoice 处理语音包
func handleVoice(device *WSDevice, packet *WSPacket, rawData []byte) {
	txGroupID := device.GetGroupID()
	// 1. 发送授权只依赖已投影到内存的 Session 路由。
	if !groupaccess.CanTransmitRoute(device.IsDisabledSend(), txGroupID, txGroupID) {
		return
	}
	if !udphub.AuthorizeCenterLocalWS(device, txGroupID) {
		return
	}
	// 2. 通信录制：记录 WebSocket 客户端的上行语音数据
	if len(packet.DATA) > 0 {
		var groupID *uint
		var userID *uint

		// 安全提取群组 ID
		if txGroupID > 0 {
			gid := uint(txGroupID)
			groupID = &gid
		}

		// 安全提取用户 ID
		if device.UserID > 0 {
			uid := uint(device.UserID)
			userID = &uid
		}

		// 使用实际的设备型号（100-105）作为 SSID
		recordSSID := device.DevModel
		sourceKey := udphub.GhostCommRecordSourceKey("ws", device.UserID, recordSSID, device.SessionID)
		sender := udphub.CommSenderSnapshot{
			Username: device.GetUsername(), CallSign: device.GetCallSign(), Nickname: device.GetNickname(), DevModel: int(device.DevModel),
		}

		udphub.RecordCommPacket(sourceKey, 0, recordSSID, groupID, userID, sender, packet.DATA)
	}

	// 3. 路由语音到 UDP 设备
	udphub.BroadcastVoiceToUDP(device, packet.DATA, txGroupID)

	// 4. 统计信息更新：每一帧标准的 Opus 16K 数据视为 63ms 的理论时长
	device.VoiceTime += 63
}

// handleTextMessage 处理文本消息
func handleTextMessage(device *WSDevice, packet *WSPacket) {
	txGroupID := device.GetGroupID()
	if !groupaccess.CanTransmitRoute(device.IsDisabledSend(), txGroupID, txGroupID) {
		return
	}
	if !udphub.AuthorizeCenterLocalWS(device, txGroupID) {
		return
	}

	// 2. 文本消息记录：直接写入数据库
	if len(packet.DATA) > 0 {
		var groupID *uint
		var userID *uint

		if txGroupID > 0 {
			gid := uint(txGroupID)
			groupID = &gid
		}
		if device.UserID > 0 {
			uid := uint(device.UserID)
			userID = &uid
		}

		// 使用实际的设备型号（100-105）作为 SSID
		recordSSID := device.DevModel
		sender := udphub.CommSenderSnapshot{
			Username: device.GetUsername(), CallSign: device.GetCallSign(), Nickname: device.GetNickname(), DevModel: int(device.DevModel),
		}

		udphub.RecordTextMessage(0, recordSSID, groupID, userID, sender, string(packet.DATA))
	}

	// 3. 路由文本消息到 UDP 设备
	udphub.BroadcastTextToUDP(device, packet.DATA, txGroupID)
}
