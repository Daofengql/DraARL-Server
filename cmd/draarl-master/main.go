package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"draarl/internal/hotreload"
)

type cliOptions struct {
	configPath        string
	workerBin         string
	workerArgs        string
	ctlSock           string
	ctlMode           os.FileMode
	httpAddrOverride  string
	udpAddrOverride   string
	doStatus          bool
	doReload          bool
	doRecover         bool
	expectVersion     string
	healthURL         string
	versionURL        string
	healthAttempts    int
	healthIntervalMS  int
	stabilityDelayMS  int
	quietWindowMS     int
	maxQuietWaitMS    int
	standbyTimeoutMS  int
	releaseTimeoutMS  int
	activateTimeoutMS int
	drainTimeoutMS    int
	rollbackGraceMS   int
}

func main() {
	var opts cliOptions
	var ctlModeRaw string
	flag.StringVar(&opts.configPath, "c", "", "DraARL 配置文件路径")
	flag.StringVar(&opts.workerBin, "bin", "", "DraARL worker 可执行文件路径")
	flag.StringVar(&opts.workerArgs, "worker-args", "", "附加 worker 参数（逗号分隔，仅测试使用）")
	flag.StringVar(&opts.ctlSock, "ctl", "/var/lib/draarl-deploy/master.sock", "Master 控制 Unix Socket 路径")
	flag.StringVar(&ctlModeRaw, "ctl-mode", "0600", "Master 控制 Socket 权限（八进制）")
	flag.StringVar(&opts.httpAddrOverride, "http-addr", "", "覆盖 HTTP 监听地址（仅测试使用）")
	flag.StringVar(&opts.udpAddrOverride, "udp-addr", "", "覆盖 UDP 监听地址（仅测试使用）")

	flag.BoolVar(&opts.doStatus, "status", false, "查询 Master 与当前 Worker 状态")
	flag.BoolVar(&opts.doReload, "reload", false, "触发无停机热升级")
	flag.BoolVar(&opts.doRecover, "recover", false, "在激活失败回滚旧二进制后恢复 Worker")
	flag.StringVar(&opts.expectVersion, "expect-version", "", "期望的目标/回滚版本号")
	flag.StringVar(&opts.healthURL, "health-url", "", "就绪检查 URL（如 http://127.0.0.1:9000/readyz）")
	flag.StringVar(&opts.versionURL, "version-url", "", "版本检查 URL（如 http://127.0.0.1:9000/api/platform/info）")
	flag.IntVar(&opts.healthAttempts, "health-attempts", 30, "就绪检查最大尝试次数")
	flag.IntVar(&opts.healthIntervalMS, "health-interval-ms", 2000, "就绪检查间隔（毫秒）")
	flag.IntVar(&opts.stabilityDelayMS, "stability-delay-ms", 3000, "首次就绪后的防闪退复检等待（毫秒）")
	flag.IntVar(&opts.quietWindowMS, "quiet-window-ms", 400, "热切换前等待语音静默窗口（毫秒）")
	flag.IntVar(&opts.maxQuietWaitMS, "max-quiet-wait-ms", 2500, "热切换前最长等待语音静默（毫秒）")
	flag.IntVar(&opts.standbyTimeoutMS, "standby-timeout-ms", 30000, "Standby 预热超时（毫秒）")
	flag.IntVar(&opts.releaseTimeoutMS, "release-timeout-ms", 15000, "旧 Worker 释放活跃权超时（毫秒）")
	flag.IntVar(&opts.activateTimeoutMS, "activate-timeout-ms", 20000, "新 Worker 激活超时（毫秒）")
	flag.IntVar(&opts.drainTimeoutMS, "drain-timeout-ms", 5000, "旧 Worker 排空退出超时（毫秒）")
	flag.IntVar(&opts.rollbackGraceMS, "rollback-grace-ms", 20000, "等待回滚恢复超时后自动自愈（毫秒，0 表示禁用）")
	flag.Parse()

	parsedMode, err := strconv.ParseUint(strings.TrimSpace(ctlModeRaw), 8, 32)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid -ctl-mode %q: %v\n", ctlModeRaw, err)
		os.Exit(hotreload.ExitError)
	}
	opts.ctlMode = os.FileMode(parsedMode)

	code := runMaster(opts)
	os.Exit(code)
}
