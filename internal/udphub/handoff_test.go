package udphub

import (
	"context"
	"net"
	"testing"
	"time"

	"draarl/internal/ghostsession"
	"draarl/internal/models"
	"draarl/internal/protocol"
	"github.com/google/uuid"
)

func TestRuntimeHandoffSnapshotRoundTrip(t *testing.T) {
	oldCache := globalGroupCacheAtomic.Load()
	oldOwnerMap := devOwnerSSIDMap
	oldUserMap := devUsernameSSIDMap
	oldCallMap := devCallsignSSIDMap
	t.Cleanup(func() {
		if oldCache != nil {
			globalGroupCacheAtomic.Store(oldCache)
		}
		runtimeIndexMu.Lock()
		devOwnerSSIDMap = oldOwnerMap
		devUsernameSSIDMap = oldUserMap
		devCallsignSSIDMap = oldCallMap
		runtimeIndexMu.Unlock()
		InvalidateDomainReceiverCache()
	})

	pool := &CurrentConnPool{DevConnMap: make(map[string]*models.Device)}
	group := &models.Group{
		ID:       999,
		Status:   1,
		DevMap:   make(map[int]*models.Device),
		ConnPool: pool,
	}
	globalGroupCacheAtomic.Store(map[int]*models.Group{999: group})

	now := time.Now()
	onlineAddr := &net.UDPAddr{IP: net.ParseIP("198.51.100.10"), Port: 41001}
	realAddr := &net.UDPAddr{IP: net.ParseIP("203.0.113.20"), Port: 42002}
	onlineDev := &models.Device{
		ID:             11,
		OwnerID:        7,
		Username:       "alice",
		CallSign:       "BG5ALI",
		SSID:           1,
		DevModel:       4,
		MAC:            "AA:BB:CC:DD:EE:FF",
		GroupID:        999,
		ISOnline:       true,
		UDPAddr:        onlineAddr,
		RealUDPAddr:    realAddr,
		LastOnlineIP:   "203.0.113.20",
		QTH:            "Hangzhou",
		OnlineTime:     now.Add(-time.Minute),
		LastPacketTime: now.Add(-time.Second),
	}
	offlineDev := &models.Device{
		ID:             12,
		OwnerID:        8,
		Username:       "bob",
		CallSign:       "BG5BOB",
		SSID:           1,
		GroupID:        999,
		ISOnline:       false,
		UDPAddr:        onlineAddr,
		LastPacketTime: now.Add(-time.Second),
	}
	staleDev := &models.Device{
		ID:             13,
		OwnerID:        9,
		Username:       "carol",
		CallSign:       "BG5CAR",
		SSID:           1,
		GroupID:        999,
		ISOnline:       true,
		UDPAddr:        onlineAddr,
		LastPacketTime: now.Add(-runtimeDeviceActiveTimeout - time.Second),
	}
	ghostDev := &models.Device{
		ID:             14,
		OwnerID:        10,
		Username:       "web",
		CallSign:       "BG5WEB",
		SSID:           105,
		GroupID:        999,
		ISOnline:       true,
		UDPAddr:        onlineAddr,
		LastPacketTime: now,
	}

	replaceRuntimeDeviceMaps(
		map[string]*models.Device{
			getOwnerSSIDKey(onlineDev.OwnerID, onlineDev.SSID):   onlineDev,
			getOwnerSSIDKey(offlineDev.OwnerID, offlineDev.SSID): offlineDev,
			getOwnerSSIDKey(staleDev.OwnerID, staleDev.SSID):     staleDev,
			getOwnerSSIDKey(ghostDev.OwnerID, ghostDev.SSID):     ghostDev,
		},
		map[string]*models.Device{},
		map[string]*models.Device{},
	)

	snap := ExportRuntimeHandoffSnapshot()
	if snap.Version != RuntimeHandoffSnapshotVersion {
		t.Fatalf("version=%d want=%d", snap.Version, RuntimeHandoffSnapshotVersion)
	}
	if len(snap.Devices) != 1 || snap.Devices[0].ID != 11 {
		t.Fatalf("exported devices=%+v, want only device 11", snap.Devices)
	}

	// Simulate fresh worker loading offline metadata from DB.
	freshDev := &models.Device{
		ID:       11,
		OwnerID:  7,
		Username: "alice",
		CallSign: "BG5ALI",
		SSID:     1,
		GroupID:  999,
		ISOnline: false,
	}
	replaceRuntimeDeviceMaps(
		map[string]*models.Device{getOwnerSSIDKey(7, 1): freshDev},
		map[string]*models.Device{},
		map[string]*models.Device{},
	)

	if restored := RestoreRuntimeHandoffSnapshot(&RuntimeHandoffSnapshot{Version: 99, Devices: snap.Devices}); restored != 0 {
		t.Fatalf("unsupported version restored %d devices", restored)
	}
	if restored := RestoreRuntimeHandoffSnapshot(snap); restored != 1 {
		t.Fatalf("restored=%d want=1", restored)
	}
	state := freshDev.RuntimeSnapshot()
	if !state.ISOnline || state.UDPAddr == nil || state.UDPAddr.String() != onlineAddr.String() {
		t.Fatalf("unexpected restored state: %+v", state)
	}
	if state.RealUDPAddr == nil || state.RealUDPAddr.String() != realAddr.String() {
		t.Fatalf("unexpected restored real addr: %+v", state.RealUDPAddr)
	}
	if state.QTH != "Hangzhou" || state.MAC != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("unexpected restored metadata: qth=%q mac=%q", state.QTH, state.MAC)
	}
	if len(pool.snapshotConnList()) != 1 {
		t.Fatalf("group pool not populated: %d", len(pool.snapshotConnList()))
	}
}

func TestWaitForVoiceQuietWindow(t *testing.T) {
	ResetAcceptedVoiceActivity(time.Now().Add(-time.Minute))
	if !WaitForVoiceQuietWindow(context.Background(), 100*time.Millisecond, 300*time.Millisecond) {
		t.Fatal("expected immediate quiet window when no voice activity exists")
	}

	MarkAcceptedVoiceGroups([]int{999}, time.Now())
	start := time.Now()
	if !WaitForVoiceQuietWindow(context.Background(), 80*time.Millisecond, 500*time.Millisecond) {
		t.Fatal("expected quiet window to succeed after brief wait")
	}
	if elapsed := time.Since(start); elapsed < 60*time.Millisecond {
		t.Fatalf("returned too early: %v", elapsed)
	}

	MarkAcceptedVoiceGroups([]int{999}, time.Now())
	if WaitForVoiceQuietWindow(context.Background(), 5*time.Second, 80*time.Millisecond) {
		t.Fatal("expected maxWait timeout to return false while voice is active")
	}
}

func TestRuntimeHandoffGhostSessionRoundTripAndCenterReactivate(t *testing.T) {
	oldRegistry := ghostsession.Global
	oldGhostMgr := GlobalUDPGhostManager
	oldCache := globalGroupCacheAtomic.Load()
	oldOwnerMap := devOwnerSSIDMap
	oldUserMap := devUsernameSSIDMap
	oldCallMap := devCallsignSSIDMap
	oldHooks := centerHooks()

	ghostsession.Global = ghostsession.NewRegistry(4, 4)
	GlobalUDPGhostManager = newUDPGhostManager()
	t.Cleanup(func() {
		ghostsession.Global = oldRegistry
		GlobalUDPGhostManager = oldGhostMgr
		SetCenterInterconnectHooks(oldHooks)
		if oldCache != nil {
			globalGroupCacheAtomic.Store(oldCache)
		}
		runtimeIndexMu.Lock()
		devOwnerSSIDMap = oldOwnerMap
		devUsernameSSIDMap = oldUserMap
		devCallsignSSIDMap = oldCallMap
		runtimeIndexMu.Unlock()
		InvalidateDomainReceiverCache()
	})

	now := time.Now()
	instanceID := uuid.NewString()
	udpAddr := &net.UDPAddr{IP: net.ParseIP("198.51.100.55"), Port: 51001}
	realAddr := &net.UDPAddr{IP: net.ParseIP("203.0.113.55"), Port: 52002}
	ghostDev := &models.Device{
		OwnerID:              21,
		Username:             "android_user",
		CallSign:             "BG5AND",
		Nickname:             "Android",
		SSID:                 protocol.SSIDGhostAndroid,
		CallSignSSID:         protocol.GetCallSignSSID("BG5AND", protocol.SSIDGhostAndroid),
		DevModel:             protocol.DraARLDevModelAndroid,
		GroupID:              1000,
		GhostRxGroupIDs:      []int{1000, 1002},
		GhostProtocolVersion: protocol.GhostAuthPayloadVersion,
		GhostCapabilities:    []string{ghostsession.CapabilityMultiReceiveV1, ghostsession.CapabilitySourceGroupV1},
		ClientInstanceID:     instanceID,
		ISOnline:             true,
		UDPAddr:              udpAddr,
		RealUDPAddr:          realAddr,
		OnlineTime:           now.Add(-time.Minute),
		LastPacketTime:       now.Add(-time.Second),
	}
	sess, err := ghostsession.Global.Register(ghostsession.Registration{
		ClientInstanceID: instanceID,
		OwnerID:          21,
		Username:         "android_user",
		CallSign:         "BG5AND",
		Nickname:         "Android",
		DevModel:         protocol.DraARLDevModelAndroid,
		SSID:             protocol.SSIDGhostAndroid,
		Transport:        ghostsession.TransportUDP,
		Endpoint:         udpAddr.String(),
		ProtocolVersion:  protocol.GhostAuthPayloadVersion,
		Capabilities:     []string{ghostsession.CapabilityMultiReceiveV1, ghostsession.CapabilitySourceGroupV1},
		Routing:          ghostsession.Routing{TxGroupID: 1000, RxGroupIDs: []int{1000, 1002}},
		Now:              now,
	}, newUDPGhostController(ghostDev))
	if err != nil {
		t.Fatalf("register ghost session: %v", err)
	}
	ghostDev.UpdateRuntime(func(current *models.Device) {
		current.GhostSessionID = sess.SessionID
		current.GhostSessionTag = sess.SessionTag
	})
	if _, err := GlobalUDPGhostManager.RegisterSession(ghostDev); err != nil {
		t.Fatalf("publish ghost session: %v", err)
	}

	physDev := &models.Device{
		ID:             99,
		OwnerID:        22,
		Username:       "radio_user",
		CallSign:       "BG5RAD",
		SSID:           1,
		DevModel:       protocol.DraARLDevModelBox32ANAE,
		GroupID:        1000,
		ISOnline:       true,
		UDPAddr:        udpAddr,
		RealUDPAddr:    realAddr,
		OnlineTime:     now.Add(-time.Minute),
		LastPacketTime: now.Add(-time.Second),
	}
	pool := &CurrentConnPool{DevConnMap: make(map[string]*models.Device)}
	globalGroupCacheAtomic.Store(map[int]*models.Group{
		1000: {ID: 1000, Status: 1, DevMap: make(map[int]*models.Device), ConnPool: pool},
	})
	replaceRuntimeDeviceMaps(
		map[string]*models.Device{getOwnerSSIDKey(physDev.OwnerID, physDev.SSID): physDev},
		map[string]*models.Device{},
		map[string]*models.Device{},
	)

	snap := ExportRuntimeHandoffSnapshot()
	if len(snap.Devices) != 1 || len(snap.GhostSessions) != 1 {
		t.Fatalf("exported physical=%d ghost=%d, want 1/1", len(snap.Devices), len(snap.GhostSessions))
	}

	// Simulate fresh worker runtime with empty ghost registry and offline DB row.
	ghostsession.Global = ghostsession.NewRegistry(4, 4)
	GlobalUDPGhostManager = newUDPGhostManager()
	freshPhys := &models.Device{
		ID:       99,
		OwnerID:  22,
		Username: "radio_user",
		CallSign: "BG5RAD",
		SSID:     1,
		DevModel: protocol.DraARLDevModelBox32ANAE,
		GroupID:  1000,
		ISOnline: false,
	}
	replaceRuntimeDeviceMaps(
		map[string]*models.Device{getOwnerSSIDKey(22, 1): freshPhys},
		map[string]*models.Device{},
		map[string]*models.Device{},
	)

	if restored := RestoreRuntimeHandoffSnapshot(snap); restored != 2 {
		t.Fatalf("restored=%d want=2", restored)
	}

	// Verify exact session tag & packet resolution work immediately without re-auth.
	raw := protocol.EncodeDraARLv1("android_user", "", protocol.SSIDGhostAndroid, protocol.DraARLTypeHeartbeat, protocol.DraARLDevModelAndroid, 0, "", nil)
	tagged, ok := protocol.WithReservedUint32(raw, sess.SessionTag)
	if !ok {
		t.Fatal("WithReservedUint32 failed")
	}
	pkt, err := protocol.NewDraARLv1RoutingPacket(udpAddr, tagged)
	if err != nil {
		t.Fatalf("decode tagged packet: %v", err)
	}
	defer protocol.ReleaseDraARLv1RoutingPacket(pkt)
	resolved, isGhost := getDeviceForPacket(pkt, udpAddr)
	if !isGhost || resolved == nil || resolved.RuntimeSnapshot().GhostSessionID != sess.SessionID {
		t.Fatalf("getDeviceForPacket failed after restore: isGhost=%t resolved=%v", isGhost, resolved)
	}
	if regSess, found := ghostsession.Global.FindByTag(sess.SessionTag); !found || regSess.SessionID != sess.SessionID {
		t.Fatalf("ghostsession.Global.FindByTag failed: found=%t sess=%+v", found, regSess)
	}

	// Verify centre interconnect re-registration activates both physical and ghost devices.
	var activatedIDs []string
	var nextEpoch uint64
	SetCenterInterconnectHooks(CenterInterconnectHooks{
		Activate: func(src *CenterLocalSource) error {
			nextEpoch++
			src.SessionID = nextEpoch
			src.SessionEpoch = nextEpoch
			if src.GhostSessionID != "" {
				activatedIDs = append(activatedIDs, "ghost:"+src.GhostSessionID)
			} else {
				activatedIDs = append(activatedIDs, "phys:"+src.Username)
			}
			return nil
		},
	})
	if count := ActivateRestoredCenterDevices(); count != 2 || len(activatedIDs) != 2 {
		t.Fatalf("ActivateRestoredCenterDevices count=%d activated=%v, want 2", count, activatedIDs)
	}
	if freshPhys.RuntimeSnapshot().InterconnectSessionID == 0 || resolved.RuntimeSnapshot().InterconnectSessionID == 0 {
		t.Fatalf("expected non-zero interconnect sessions after activation")
	}
}
