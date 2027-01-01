package udphub

import (
	"log"
	"net"
	"time"

	"draarl/internal/ghostsession"
	"draarl/internal/models"
	"draarl/internal/protocol"
)

// RuntimeHandoffSnapshotVersion versions the online device state passed across
// worker generations during a Route B hot reload.
const RuntimeHandoffSnapshotVersion = 1

// RuntimeHandoffSnapshot holds online physical device and UDP ghost sessions
// transferred from an outgoing worker to its successor.
type RuntimeHandoffSnapshot struct {
	Version       int                           `json:"version"`
	ExportedAt    time.Time                     `json:"exported_at"`
	Devices       []RuntimeDeviceSnapshot       `json:"devices"`
	GhostSessions []RuntimeGhostSessionSnapshot `json:"ghost_sessions,omitempty"`
}

// RuntimeDeviceSnapshot captures the minimum mutable routing state needed to
// resume forwarding immediately without waiting for each radio's next heartbeat.
type RuntimeDeviceSnapshot struct {
	ID             int       `json:"id"`
	OwnerID        int       `json:"owner_id"`
	Username       string    `json:"username"`
	CallSign       string    `json:"callsign"`
	Nickname       string    `json:"nickname"`
	SSID           byte      `json:"ssid"`
	DevModel       byte      `json:"dev_model"`
	MAC            string    `json:"mac,omitempty"`
	GroupID        int       `json:"group_id"`
	UDPAddr        string    `json:"udp_addr"`
	RealUDPAddr    string    `json:"real_udp_addr,omitempty"`
	LastOnlineIP   string    `json:"last_online_ip,omitempty"`
	QTH            string    `json:"qth,omitempty"`
	OnlineTime     time.Time `json:"online_time,omitempty"`
	LastPacketTime time.Time `json:"last_packet_time"`
}

// RuntimeGhostSessionSnapshot captures an authenticated UDP ghost session so
// mobile/desktop UDP clients survive hot reload without re-authenticating.
type RuntimeGhostSessionSnapshot struct {
	SessionID        string    `json:"session_id"`
	SessionTag       uint32    `json:"session_tag"`
	ClientInstanceID string    `json:"client_instance_id"`
	OwnerID          int       `json:"owner_id"`
	Username         string    `json:"username"`
	CallSign         string    `json:"callsign"`
	Nickname         string    `json:"nickname"`
	SSID             byte      `json:"ssid"`
	DevModel         byte      `json:"dev_model"`
	GroupID          int       `json:"group_id"`
	RxGroupIDs       []int     `json:"rx_group_ids"`
	UDPAddr          string    `json:"udp_addr"`
	RealUDPAddr      string    `json:"real_udp_addr,omitempty"`
	ProtocolVersion  uint16    `json:"protocol_version"`
	Capabilities     []string  `json:"capabilities"`
	DisableSend      bool      `json:"disable_send,omitempty"`
	DisableRecv      bool      `json:"disable_recv,omitempty"`
	OnlineTime       time.Time `json:"online_time,omitempty"`
	LastPacketTime   time.Time `json:"last_packet_time"`
}

// UDPStartOptions customizes UDP runtime startup for managed hot reloads.
type UDPStartOptions struct {
	InheritedConn       *net.UDPConn
	SkipOfflineReset    bool
	InitialHandoffState *RuntimeHandoffSnapshot
}

// ExportRuntimeHandoffSnapshot exports all recently active physical UDP devices
// and authenticated UDP ghost sessions.
func ExportRuntimeHandoffSnapshot() *RuntimeHandoffSnapshot {
	now := time.Now()
	snapshot := &RuntimeHandoffSnapshot{
		Version:       RuntimeHandoffSnapshotVersion,
		ExportedAt:    now,
		Devices:       make([]RuntimeDeviceSnapshot, 0),
		GhostSessions: make([]RuntimeGhostSessionSnapshot, 0),
	}
	rangeOwnerDevices(func(dev *models.Device) {
		if dev == nil {
			return
		}
		state := dev.RuntimeSnapshot()
		if protocol.IsGhostSSID(state.SSID) {
			return
		}
		if !state.ISOnline || state.UDPAddr == nil || state.LastPacketTime.IsZero() {
			return
		}
		if now.Sub(state.LastPacketTime) > runtimeDeviceActiveTimeout {
			return
		}
		realAddr := ""
		if state.RealUDPAddr != nil {
			realAddr = state.RealUDPAddr.String()
		}
		snapshot.Devices = append(snapshot.Devices, RuntimeDeviceSnapshot{
			ID:             state.ID,
			OwnerID:        state.OwnerID,
			Username:       state.Username,
			CallSign:       state.CallSign,
			Nickname:       state.Nickname,
			SSID:           state.SSID,
			DevModel:       state.DevModel,
			MAC:            state.MAC,
			GroupID:        state.GroupID,
			UDPAddr:        state.UDPAddr.String(),
			RealUDPAddr:    realAddr,
			LastOnlineIP:   state.LastOnlineIP,
			QTH:            state.QTH,
			OnlineTime:     state.OnlineTime,
			LastPacketTime: state.LastPacketTime,
		})
	})

	for _, ghost := range GlobalUDPGhostManager.GetAll() {
		if ghost == nil {
			continue
		}
		state := ghost.RuntimeSnapshot()
		if !state.ISOnline || state.GhostSessionID == "" || state.GhostSessionTag == 0 || state.UDPAddr == nil || state.LastPacketTime.IsZero() {
			continue
		}
		if now.Sub(state.LastPacketTime) > runtimeDeviceActiveTimeout {
			continue
		}
		session, ok := ghostsession.Global.Get(state.GhostSessionID)
		if !ok || !session.Connected || session.Transport != ghostsession.TransportUDP {
			continue
		}
		realAddr := ""
		if state.RealUDPAddr != nil {
			realAddr = state.RealUDPAddr.String()
		}
		rxGroups := append([]int(nil), state.GhostRxGroupIDs...)
		if len(rxGroups) == 0 {
			rxGroups = append([]int(nil), session.RxGroupIDs...)
		}
		caps := append([]string(nil), state.GhostCapabilities...)
		if len(caps) == 0 {
			caps = append([]string(nil), session.Capabilities...)
		}
		onlineTime := state.OnlineTime
		if onlineTime.IsZero() {
			onlineTime = session.CreatedAt
		}
		snapshot.GhostSessions = append(snapshot.GhostSessions, RuntimeGhostSessionSnapshot{
			SessionID:        session.SessionID,
			SessionTag:       session.SessionTag,
			ClientInstanceID: session.ClientInstanceID,
			OwnerID:          state.OwnerID,
			Username:         state.Username,
			CallSign:         state.CallSign,
			Nickname:         state.Nickname,
			SSID:             state.SSID,
			DevModel:         state.DevModel,
			GroupID:          state.GroupID,
			RxGroupIDs:       rxGroups,
			UDPAddr:          state.UDPAddr.String(),
			RealUDPAddr:      realAddr,
			ProtocolVersion:  state.GhostProtocolVersion,
			Capabilities:     caps,
			DisableSend:      state.DisableSend,
			DisableRecv:      state.DisableRecv,
			OnlineTime:       onlineTime,
			LastPacketTime:   state.LastPacketTime,
		})
	}
	return snapshot
}

// RestoreRuntimeHandoffSnapshot applies transferred online device endpoints
// and UDP ghost sessions after loadAllDevices() completes and before the UDP
// pipeline starts reading.
func RestoreRuntimeHandoffSnapshot(snapshot *RuntimeHandoffSnapshot) int {
	if snapshot == nil || snapshot.Version != RuntimeHandoffSnapshotVersion || (len(snapshot.Devices) == 0 && len(snapshot.GhostSessions) == 0) {
		return 0
	}
	now := time.Now()
	minPacketTime := now.Add(-2 * time.Second)
	restoredPhysical := 0
	for _, item := range snapshot.Devices {
		if item.OwnerID <= 0 || protocol.IsGhostSSID(item.SSID) || item.UDPAddr == "" {
			continue
		}
		udpAddr, err := net.ResolveUDPAddr("udp", item.UDPAddr)
		if err != nil {
			continue
		}
		realAddr := udpAddr
		if item.RealUDPAddr != "" {
			if parsed, parseErr := net.ResolveUDPAddr("udp", item.RealUDPAddr); parseErr == nil {
				realAddr = parsed
			}
		}
		dev := findDeviceByOwnerSSIDFromMemory(item.OwnerID, item.SSID)
		if dev == nil {
			continue
		}
		lastPacket := item.LastPacketTime
		if lastPacket.IsZero() || now.Sub(lastPacket) > runtimeDeviceActiveTimeout {
			continue
		}
		if lastPacket.Before(minPacketTime) {
			lastPacket = minPacketTime
		}
		onlineTime := item.OnlineTime
		if onlineTime.IsZero() {
			onlineTime = now
		}
		dev.UpdateRuntime(func(current *models.Device) {
			current.UDPAddr = udpAddr
			current.RealUDPAddr = realAddr
			current.ISOnline = true
			current.OnlineTime = onlineTime
			current.LastPacketTime = lastPacket
			if item.LastOnlineIP != "" {
				current.LastOnlineIP = item.LastOnlineIP
			}
			if item.QTH != "" {
				current.QTH = item.QTH
			}
			if item.MAC != "" {
				current.MAC = item.MAC
			}
		})
		state := dev.RuntimeSnapshot()
		if state.GroupID > 0 {
			if gp, ok := GetGroupFromCache(state.GroupID); ok && gp != nil {
				syncDeviceConnPool(getGroupConnPool(gp), dev, udpAddr)
			}
		}
		restoredPhysical++
	}

	restoredGhost := 0
	for _, item := range snapshot.GhostSessions {
		if item.OwnerID <= 0 || item.SessionID == "" || item.SessionTag == 0 || item.UDPAddr == "" || !protocol.IsGhostDevModel(item.DevModel) {
			continue
		}
		udpAddr, err := net.ResolveUDPAddr("udp", item.UDPAddr)
		if err != nil {
			continue
		}
		realAddr := udpAddr
		if item.RealUDPAddr != "" {
			if parsed, parseErr := net.ResolveUDPAddr("udp", item.RealUDPAddr); parseErr == nil {
				realAddr = parsed
			}
		}
		lastPacket := item.LastPacketTime
		if lastPacket.IsZero() || now.Sub(lastPacket) > runtimeDeviceActiveTimeout {
			continue
		}
		if lastPacket.Before(minPacketTime) {
			lastPacket = minPacketTime
		}
		onlineTime := item.OnlineTime
		if onlineTime.IsZero() {
			onlineTime = now
		}
		ssid := item.SSID
		if ssid == 0 {
			ssid = protocol.GetGhostSSID(item.DevModel)
		}
		device := &models.Device{
			Username:             item.Username,
			CallSign:             item.CallSign,
			Nickname:             item.Nickname,
			SSID:                 ssid,
			OwnerID:              item.OwnerID,
			CallSignSSID:         protocol.GetCallSignSSID(item.CallSign, ssid),
			DevModel:             item.DevModel,
			GroupID:              item.GroupID,
			Priority:             100,
			Status:               0,
			ISOnline:             true,
			UDPAddr:              udpAddr,
			RealUDPAddr:          realAddr,
			OnlineTime:           onlineTime,
			LastPacketTime:       lastPacket,
			DisableSend:          item.DisableSend,
			DisableRecv:          item.DisableRecv,
			GhostSessionID:       item.SessionID,
			GhostSessionTag:      item.SessionTag,
			ClientInstanceID:     item.ClientInstanceID,
			GhostRxGroupIDs:      append([]int(nil), item.RxGroupIDs...),
			GhostProtocolVersion: item.ProtocolVersion,
			GhostCapabilities:    append([]string(nil), item.Capabilities...),
		}
		session, err := ghostsession.Global.RestoreSession(ghostsession.Session{
			SessionID:        item.SessionID,
			SessionTag:       item.SessionTag,
			ClientInstanceID: item.ClientInstanceID,
			OwnerID:          item.OwnerID,
			Username:         item.Username,
			CallSign:         item.CallSign,
			Nickname:         item.Nickname,
			DevModel:         item.DevModel,
			SSID:             ssid,
			Transport:        ghostsession.TransportUDP,
			Endpoint:         udpEndpointString(udpAddr),
			ProtocolVersion:  item.ProtocolVersion,
			Capabilities:     item.Capabilities,
			CreatedAt:        onlineTime,
			LastActivity:     lastPacket,
			Connected:        true,
			TxGroupID:        item.GroupID,
			RxGroupIDs:       item.RxGroupIDs,
			DisableSend:      item.DisableSend,
			DisableRecv:      item.DisableRecv,
		}, newUDPGhostController(device))
		if err != nil {
			log.Printf("[UDP-GHOST] hot-reload restore skipped session=%s: %v", ghostsession.ShortID(item.SessionID), err)
			continue
		}
		device.UpdateRuntime(func(current *models.Device) {
			current.GhostSessionID = session.SessionID
			current.GhostSessionTag = session.SessionTag
			current.ClientInstanceID = session.ClientInstanceID
			current.GhostCapabilities = append([]string(nil), session.Capabilities...)
			current.GroupID = session.TxGroupID
			current.GhostRxGroupIDs = append([]int(nil), session.RxGroupIDs...)
		})
		if _, err := GlobalUDPGhostManager.RegisterSession(device); err != nil {
			ghostsession.Global.Remove(session.SessionID)
			log.Printf("[UDP-GHOST] hot-reload publish failed session=%s: %v", ghostsession.ShortID(session.SessionID), err)
			continue
		}
		restoredGhost++
	}

	if restoredPhysical > 0 || restoredGhost > 0 {
		InvalidateDomainReceiverCache()
	}
	log.Printf("[UDP] hot-reload snapshot restored physical=%d/%d ghost=%d/%d",
		restoredPhysical, len(snapshot.Devices), restoredGhost, len(snapshot.GhostSessions))
	return restoredPhysical + restoredGhost
}

// ActivateRestoredCenterDevices re-registers restored online physical devices
// and UDP ghost sessions into centre interconnect after hooks are installed.
func ActivateRestoredCenterDevices() int {
	if !CenterInterconnectActive() {
		return 0
	}
	activated := 0
	rangeOwnerDevices(func(dev *models.Device) {
		if dev == nil {
			return
		}
		state := dev.RuntimeSnapshot()
		if state.ID <= 0 || protocol.IsGhostSSID(state.SSID) || !state.ISOnline || state.InterconnectSessionID != 0 {
			return
		}
		if err := activateAndPersistCenterDevice(dev); err != nil {
			log.Printf("[INTERCONNECT] hot-reload re-activate physical device %d failed: %v", state.ID, err)
			return
		}
		activated++
	})
	for _, ghost := range GlobalUDPGhostManager.GetAll() {
		if ghost == nil {
			continue
		}
		state := ghost.RuntimeSnapshot()
		if !state.ISOnline || state.InterconnectSessionID != 0 {
			continue
		}
		if err := ActivateCenterLocalDevice(ghost); err != nil {
			log.Printf("[INTERCONNECT] hot-reload re-activate ghost session %s failed: %v", ghostsession.ShortID(state.GhostSessionID), err)
			continue
		}
		activated++
	}
	log.Printf("[INTERCONNECT] hot-reload re-registered %d restored device/session(s)", activated)
	return activated
}

// ReleaseUDPRuntimeForHandoff stops the UDP reader/workers first so all
// in-flight packets finish mutating runtime state, then exports the exact
// post-drain snapshot without marking devices offline in MySQL.
func ReleaseUDPRuntimeForHandoff() *RuntimeHandoffSnapshot {
	var snapshot *RuntimeHandoffSnapshot
	stopUDPRuntime(func() {
		snapshot = ExportRuntimeHandoffSnapshot()
	})
	if snapshot == nil {
		snapshot = ExportRuntimeHandoffSnapshot()
	}
	return snapshot
}
