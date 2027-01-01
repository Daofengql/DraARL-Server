package main

import (
	"context"
	"encoding/json"
	"fmt"
	stdlog "log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"draarl/internal/aprs"
	"draarl/internal/broadcast/media"
	broadcastruntime "draarl/internal/broadcast/runtime"
	"draarl/internal/buildinfo"
	"draarl/internal/config"
	"draarl/internal/gormdb"
	"draarl/internal/hotreload"
	"draarl/internal/interconnect"
	oplog "draarl/internal/log"
	"draarl/internal/server"
	"draarl/internal/udphub"
	ws "draarl/pkg/websocket"
)

func runManagedWorker(cfg *config.Configuration, srv *server.Server, udpPort int, handoff *hotreload.WorkerEnv) error {
	defer func() { _ = handoff.Close() }()

	if err := srv.CheckReadiness(context.Background()); err != nil {
		_ = handoff.Control.Send(hotreload.ControlMessage{
			Type:    hotreload.MsgError,
			Version: buildinfo.VersionString(),
			Error:   err.Error(),
		})
		return fmt.Errorf("standby readiness check failed: %w", err)
	}

	var initialSnapshot *udphub.RuntimeHandoffSnapshot
	if handoff.Mode == hotreload.ModeStandby {
		if err := handoff.Control.Send(hotreload.ControlMessage{
			Type:    hotreload.MsgStandbyReady,
			Version: buildinfo.VersionString(),
		}); err != nil {
			return fmt.Errorf("send standby_ready: %w", err)
		}
		stdlog.Printf("DraARL v%s 进入 Standby 预热就绪状态，等待 Master 激活", buildinfo.VersionString())

		msg, err := handoff.Control.Receive()
		if err != nil {
			return fmt.Errorf("wait for master command in standby: %w", err)
		}
		switch msg.Type {
		case hotreload.MsgShutdown:
			stdlog.Printf("Standby worker 收到 shutdown，无副作用退出")
			oplog.Flush()
			return nil
		case hotreload.MsgActivate:
			if len(msg.Snapshot) > 0 {
				var parsed udphub.RuntimeHandoffSnapshot
				if err := json.Unmarshal(msg.Snapshot, &parsed); err != nil {
					stdlog.Printf("[HOTRELOAD] 解析设备快照失败，将等待设备心跳重登: %v", err)
				} else {
					initialSnapshot = &parsed
				}
			}
		default:
			err := fmt.Errorf("unexpected standby command %q", msg.Type)
			_ = handoff.Control.Send(hotreload.ControlMessage{
				Type:    hotreload.MsgError,
				Version: buildinfo.VersionString(),
				Error:   err.Error(),
			})
			return err
		}
	}

	// Phase 2: Active
	gormdb.StartOperatorLogRetention(0)
	udpReady := make(chan error, 1)
	udpErrCh := make(chan error, 1)
	go func() {
		stdlog.Println("正在启动 UDP 服务器 (hotreload-managed)...")
		udpErrCh <- udphub.StartUDPServerWithOptions(udpPort, udphub.UDPStartOptions{
			InheritedConn:       handoff.UDPConn,
			SkipOfflineReset:    handoff.Mode == hotreload.ModeStandby || initialSnapshot != nil,
			InitialHandoffState: initialSnapshot,
		}, udpReady)
	}()
	if err := <-udpReady; err != nil {
		_ = handoff.Control.Send(hotreload.ControlMessage{
			Type:    hotreload.MsgError,
			Version: buildinfo.VersionString(),
			Error:   err.Error(),
		})
		return fmt.Errorf("UDP 服务器启动失败: %w", err)
	}

	var centerOnce sync.Once
	var centerRuntime *interconnect.CenterRuntime
	releaseCenter := func() {}
	if cfg.Interconnect.Enabled {
		var err error
		centerRuntime, err = startCenterInterconnect(cfg)
		if err != nil {
			udphub.StopUDPServer()
			_ = handoff.Control.Send(hotreload.ControlMessage{
				Type:    hotreload.MsgError,
				Version: buildinfo.VersionString(),
				Error:   err.Error(),
			})
			return fmt.Errorf("启动中心节点互联服务失败: %w", err)
		}
		interconnect.SetActiveCenterRuntime(centerRuntime)
		centerRuntime.Local.SetLocalRevocationHandler(func(deviceID, ownerID int, ssid byte, sessionID, sessionEpoch uint64) {
			udphub.RevokeCenterLocalSession(deviceID, ownerID, ssid, sessionID, sessionEpoch)
		})
		udphub.SetCenterInterconnectHooks(buildCenterHooks(centerRuntime))
		udphub.SetPeerDatagramHandler(centerRuntime.HTTPPeers)
		if initialSnapshot != nil {
			udphub.ActivateRestoredCenterDevices()
		}
		releaseCenter = func() {
			centerOnce.Do(func() {
				udphub.SetPeerDatagramHandler(nil)
				udphub.SetCenterInterconnectHooks(udphub.CenterInterconnectHooks{})
				interconnect.SetActiveCenterRuntime(nil)
				centerRuntime.Close()
			})
		}
		defer releaseCenter()
		stdlog.Printf("中心互联已启动: HTTP准入 + shared_udp=%s", cfg.System.Port)
	}

	stdlog.Println("正在启动 APRS 服务...")
	aprs.StartAPRSService()

	if err := media.InitProcessor(cfg); err != nil {
		aprs.StopAPRSService()
		releaseCenter()
		udphub.StopUDPServer()
		_ = handoff.Control.Send(hotreload.ControlMessage{
			Type:    hotreload.MsgError,
			Version: buildinfo.VersionString(),
			Error:   err.Error(),
		})
		return fmt.Errorf("启动自动播报媒体处理器失败: %w", err)
	}
	if err := broadcastruntime.Init(cfg); err != nil {
		_ = media.StopProcessor(context.Background())
		aprs.StopAPRSService()
		releaseCenter()
		udphub.StopUDPServer()
		_ = handoff.Control.Send(hotreload.ControlMessage{
			Type:    hotreload.MsgError,
			Version: buildinfo.VersionString(),
			Error:   err.Error(),
		})
		return fmt.Errorf("启动自动播报调度器失败: %w", err)
	}

	httpErrCh := make(chan error, 1)
	go func() {
		stdlog.Println("正在启动 HTTP 服务器 (inherited FD)...")
		if err := srv.StartWithListener(handoff.TCPListener); err != nil {
			httpErrCh <- err
		}
	}()

	if err := handoff.Control.Send(hotreload.ControlMessage{
		Type:    hotreload.MsgActiveReady,
		Version: buildinfo.VersionString(),
	}); err != nil {
		stdlog.Printf("[HOTRELOAD] 发送 active_ready 失败: %v", err)
	}

	stdlog.Printf("DraARL v%s 启动成功 (hotreload-managed, mode=%s)", buildinfo.VersionString(), handoff.Mode)

	// Phase 3: serve until release_active / shutdown / signal / fatal error.
	ctlCh := make(chan hotreload.ControlMessage, 4)
	ctlErrCh := make(chan error, 1)
	go func() {
		for {
			msg, err := handoff.Control.Receive()
			if err != nil {
				ctlErrCh <- err
				return
			}
			ctlCh <- msg
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(quit)

	activeReleased := false
	drainTimeout := 5 * time.Second
loop:
	for {
		select {
		case sig := <-quit:
			stdlog.Printf("收到退出信号: %s", sig.String())
			break loop
		case err := <-httpErrCh:
			stdlog.Printf("HTTP 服务器异常退出: %v", err)
			break loop
		case err := <-udpErrCh:
			if !activeReleased {
				if err != nil {
					stdlog.Printf("UDP 服务器异常退出: %v", err)
				} else {
					stdlog.Printf("UDP 服务器已退出")
				}
				break loop
			}
		case err := <-ctlErrCh:
			stdlog.Printf("[HOTRELOAD] 控制通道关闭: %v", err)
			break loop
		case msg := <-ctlCh:
			if msg.DrainTimeoutMS > 0 {
				drainTimeout = time.Duration(msg.DrainTimeoutMS) * time.Millisecond
			}
			switch msg.Type {
			case hotreload.MsgReleaseActive:
				if activeReleased {
					continue
				}
				activeReleased = true
				quietWindow := time.Duration(msg.QuietWindowMS) * time.Millisecond
				maxWait := time.Duration(msg.MaxWaitMS) * time.Millisecond
				if quietWindow > 0 {
					quiet := udphub.WaitForVoiceQuietWindow(context.Background(), quietWindow, maxWait)
					stdlog.Printf("[HOTRELOAD] 语音静默等待完成: quiet=%t (window=%v max=%v)", quiet, quietWindow, maxWait)
				}

				stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
				if err := broadcastruntime.Stop(stopCtx); err != nil {
					stdlog.Printf("自动播报调度器关闭失败: %v", err)
				}
				stopCancel()
				aprs.StopAPRSService()
				if err := srv.StopAccepting(); err != nil {
					stdlog.Printf("[HOTRELOAD] 停止 HTTP Accept 失败: %v", err)
				}
				if closedWS := ws.GlobalManager.CloseAllForHandoff("server_hot_reload"); closedWS > 0 {
					stdlog.Printf("[HOTRELOAD] 已通知 %d 条 WebSocket 连接优雅迁移", closedWS)
				}
				snap := udphub.ReleaseUDPRuntimeForHandoff()
				releaseCenter()
				rawSnap, marshalErr := json.Marshal(snap)
				if marshalErr != nil {
					stdlog.Printf("[HOTRELOAD] 序列化设备快照失败: %v", marshalErr)
					rawSnap = nil
				}
				if err := handoff.Control.Send(hotreload.ControlMessage{
					Type:     hotreload.MsgActiveReleased,
					Version:  buildinfo.VersionString(),
					Snapshot: rawSnap,
				}); err != nil {
					stdlog.Printf("[HOTRELOAD] 发送 active_released 失败: %v", err)
					break loop
				}
				stdlog.Printf("[HOTRELOAD] 已移交活跃权，导出 %d 台在线设备及 %d 条 UDP 幽灵会话，等待排空后退出",
					len(snap.Devices), len(snap.GhostSessions))
			case hotreload.MsgShutdown:
				stdlog.Printf("[HOTRELOAD] 收到 shutdown 指令，开始排空退出")
				break loop
			}
		}
	}

	stdlog.Println("正在关闭服务 (hotreload-managed)...")
	if !activeReleased {
		broadcastCtx, broadcastCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := broadcastruntime.Stop(broadcastCtx); err != nil {
			stdlog.Printf("自动播报调度器关闭失败: %v", err)
		}
		broadcastCancel()
	}

	httpCtx, httpCancel := context.WithTimeout(context.Background(), drainTimeout)
	if err := srv.Shutdown(httpCtx); err != nil {
		stdlog.Printf("HTTP 服务关闭失败: %v", err)
	}
	httpCancel()

	mediaCtx, mediaCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := media.StopProcessor(mediaCtx); err != nil {
		stdlog.Printf("自动播报媒体处理器关闭失败: %v", err)
	}
	mediaCancel()

	if !activeReleased {
		udphub.StopUDPServer()
		aprs.StopAPRSService()
	}
	if manager := udphub.GetPendingDeviceManager(); manager != nil {
		manager.Stop()
	}
	oplog.Flush()
	stdlog.Println("DraARL 已关闭")
	return nil
}

func buildCenterHooks(centerRuntime *interconnect.CenterRuntime) udphub.CenterInterconnectHooks {
	return udphub.CenterInterconnectHooks{
		Activate: func(source *udphub.CenterLocalSource) error {
			grant := localSourceGrant(source)
			if err := centerRuntime.Local.ActivateLocalDevice(&grant); err != nil {
				return err
			}
			source.SessionID, source.SessionEpoch = grant.SessionID, grant.SessionEpoch
			return nil
		},
		ActivateContext: func(ctx context.Context, source *udphub.CenterLocalSource) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			grant := localSourceGrant(source)
			if err := centerRuntime.Local.ActivateLocalDevice(&grant); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				centerRuntime.Local.RevokeLocalDevice(grant.SessionID, grant.SessionEpoch)
				return err
			}
			source.SessionID, source.SessionEpoch = grant.SessionID, grant.SessionEpoch
			return nil
		},
		Authorize: func(source udphub.CenterLocalSource) bool {
			return centerRuntime.Local.AuthorizeLocalDevice(localSourceGrant(&source))
		},
		AcquireVoice: func(source udphub.CenterLocalSource) bool {
			return centerRuntime.Local.AcquireLocalVoice(localSourceGrant(&source))
		},
		AcquireBroadcast:     centerRuntime.Local.AcquireScheduledBroadcast,
		AcceptBroadcastFrame: centerRuntime.Local.AcceptScheduledBroadcastFrame,
		ReleaseBroadcast:     centerRuntime.Local.ReleaseScheduledBroadcast,
		RelayPeer: func(source udphub.CenterLocalSource, data []byte) error {
			if centerRuntime.HTTPPeers == nil {
				return nil
			}
			return centerRuntime.HTTPPeers.RelayGroup(source.GroupID, data)
		},
		Revoke: func(source udphub.CenterLocalSource) {
			centerRuntime.Local.RevokeLocalDevice(source.SessionID, source.SessionEpoch)
		},
	}
}
