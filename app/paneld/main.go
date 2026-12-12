package main

// paneld 是容器内的轻量管理后端，只监听 127.0.0.1:8082，
// 由统一网关的 nginx 反代给管理面板使用（独立端口不暴露它）。
// 负责：面板设置读写与持久化、上行限速的运行时应用、
// 独立端口免密白名单、日志读取、录制目录统计。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	settingsPath  = "/etc/bililive-go/panel-settings.json"
	// 应用设置（向导）上次的限速值快照：只有它变了才覆盖面板设置
	wizardStatePath = "/etc/bililive-go/panel-wizard.json"
	// 宿主回调写入的录制目录决策，容器只读，用于面板展示与「待重启」判断
	recordStatePath = "/etc/bililive-go/record-dir.json"
	lanBypassPath   = "/tmp/lan-bypass.conf"
	runtimePath   = "/tmp/runtime.json"
	tcStatusPath  = "/tmp/tc-status.json"
	tcScript      = "/usr/local/bin/tc-domain-limit.sh"
	tcLogPath     = "/tmp/tc.log"
	nginxPidPath  = "/tmp/nginx.pid"
	logDir        = "/appdata/log"
	recordDir     = "/srv/bililive"
	btoolsAddr    = "127.0.0.1:18110"
	listenAddr    = "127.0.0.1:8082"
	maxLanBypass  = 64
	maxLogRead    = 2 << 20
	netDevPath    = "/proc/net/dev"
	netHistoryLen = 60
)

var (
	mbpsRe    = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})$`)
	domainRe  = regexp.MustCompile(`^[A-Za-z0-9.:/,_ -]*$`)
	logNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// wizardState 记录应用设置上次的限速值，用来判断「应用设置是否被改过」。
type wizardState struct {
	UploadLimitMbps    string `json:"upload_limit_mbps"`
	UploadLimitDomains string `json:"upload_limit_domains"`
}

func loadWizardState() (wizardState, bool) {
	var w wizardState
	data, err := os.ReadFile(wizardStatePath)
	if err != nil {
		return w, false
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return w, false
	}
	return w, true
}

func saveWizardState(w wizardState) {
	data, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return
	}
	tmp := wizardStatePath + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err == nil {
		_ = os.Rename(tmp, wizardStatePath)
	}
}

// Settings 是面板可调的三项设置，持久化到 @appconf。
type Settings struct {
	UploadLimitMbps    string   `json:"upload_limit_mbps"`
	UploadLimitDomains string   `json:"upload_limit_domains"`
	LanBypass          []string `json:"lan_bypass"`
}

type Server struct {
	mu       sync.Mutex
	settings Settings
	tcDev    string
	tcCmd    *exec.Cmd
	tcDone   chan struct{}
	net      *netMonitor
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func defaultSettings() Settings {
	return Settings{
		UploadLimitMbps:    envOr("UPLOAD_LIMIT_MBPS", "0"),
		UploadLimitDomains: envOr("UPLOAD_LIMIT_DOMAINS", ""),
		LanBypass:          []string{},
	}
}

// loadSettings 合并三处来源：应用设置（环境变量）、面板保存值、向导值快照。
// 规则：面板改过的限速不会被应用设置覆盖，只有应用设置里的值真的变了才采用应用设置的值。
// 升级时应用中心可能不传向导值（空字符串视为「未提供」），此时一律保留面板值。
func loadSettings() Settings {
	env := defaultSettings()
	env.UploadLimitMbps = strings.TrimSpace(env.UploadLimitMbps)
	env.UploadLimitDomains = strings.TrimSpace(env.UploadLimitDomains)
	current := wizardState{
		UploadLimitMbps:    env.UploadLimitMbps,
		UploadLimitDomains: env.UploadLimitDomains,
	}

	data, err := os.ReadFile(settingsPath)
	if err != nil {
		// 面板还没保存过设置：直接用应用设置的值，并记下快照
		saveWizardState(current)
		return env
	}
	var stored Settings
	if err := json.Unmarshal(data, &stored); err != nil {
		log.Printf("读取设置失败，使用默认值：%v", err)
		return env
	}
	s := env
	if mbpsRe.MatchString(strings.TrimSpace(stored.UploadLimitMbps)) {
		s.UploadLimitMbps = strings.TrimSpace(stored.UploadLimitMbps)
	}
	if domainRe.MatchString(stored.UploadLimitDomains) {
		s.UploadLimitDomains = stored.UploadLimitDomains
	}
	if list, err := normalizeLanBypass(stored.LanBypass); err == nil {
		s.LanBypass = list
	}

	snap, ok := loadWizardState()
	if !ok {
		// 旧版本升级上来没有快照：无法判断应用设置是否改过，保留面板值
		saveWizardState(current)
		return s
	}

	next := s
	changed := false
	if current.UploadLimitMbps != "" && current.UploadLimitMbps != snap.UploadLimitMbps &&
		mbpsRe.MatchString(current.UploadLimitMbps) {
		next.UploadLimitMbps = current.UploadLimitMbps
		changed = true
	}
	if current.UploadLimitDomains != "" && current.UploadLimitDomains != snap.UploadLimitDomains &&
		domainRe.MatchString(current.UploadLimitDomains) {
		next.UploadLimitDomains = current.UploadLimitDomains
		changed = true
	}
	saveWizardState(current)
	if changed {
		log.Printf("应用设置里的上行限速已变更，采用应用设置的值（%s Mbps）", next.UploadLimitMbps)
		if err := saveSettings(next); err != nil {
			log.Printf("保存设置失败：%v", err)
		}
		return next
	}
	return s
}

// recordState 是宿主回调写下的录制目录决策。
// Path 是期望目录；PreviousPath 是这次决策之前挂载源符号链接指向的目录，
// 容器还没重建时它才是真正在用的目录；DevMajor/DevMinor 用来和 mountinfo 对照。
type recordState struct {
	Path           string `json:"path"`
	PreviousPath   string `json:"previous_path"`
	DevMajor       int    `json:"dev_major"`
	DevMinor       int    `json:"dev_minor"`
	Source         string `json:"source"`
	Requested      string `json:"requested"`
	FallbackReason string `json:"fallback_reason"`
	UpdatedAt      string `json:"updated_at"`
}

func readRecordState() *recordState {
	data, err := os.ReadFile(recordStatePath)
	if err != nil {
		return nil
	}
	var st recordState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil
	}
	return &st
}

// mountInfoFor 从 /proc/self/mountinfo 里取某个挂载点的设备号与卷内路径。
// 录制目录是通过宿主机上的符号链接挂载的，容器里看不到宿主机路径，
// 只能靠「设备号 + 卷内路径」判断现在挂的到底是不是期望的那个目录。
func mountInfoFor(target string) (dev string, root string, ok bool) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[4] != target {
			continue
		}
		return f[2], f[3], true
	}
	return "", "", false
}

var volPrefix = regexp.MustCompile(`^/vol[0-9]+$`)

// recordPayload 把「容器当前挂载的宿主机目录」与「宿主回调期望的目录」一起给面板，
// 两者不一致说明应用设置已保存但容器还没重建。
func recordPayload() map[string]any {
	out := map[string]any{
		"host_path": "",
		"pending":   false,
	}
	dev, root, haveMount := mountInfoFor(recordDir)
	st := readRecordState()
	if st == nil {
		if haveMount {
			out["host_path"] = root
		}
		return out
	}

	mounted := ""
	if haveMount && st.Path != "" && root != "" && root != "/" &&
		dev == fmt.Sprintf("%d:%d", st.DevMajor, st.DevMinor) &&
		strings.HasSuffix(st.Path, root) &&
		volPrefix.MatchString(st.Path[:len(st.Path)-len(root)]) {
		mounted = st.Path
	} else if st.PreviousPath != "" {
		mounted = st.PreviousPath
	} else if haveMount {
		mounted = root
	}

	out["host_path"] = mounted
	out["desired_path"] = st.Path
	out["source"] = st.Source
	out["requested"] = st.Requested
	out["fallback_reason"] = st.FallbackReason
	out["updated_at"] = st.UpdatedAt
	out["pending"] = st.Path != "" && st.Path != mounted
	return out
}

func saveSettings(s Settings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := settingsPath + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, settingsPath)
}

// normalizeLanBypass 校验并去重免密来源，只接受 IP 或 CIDR。
func normalizeLanBypass(in []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range in {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
		}) {
			entry := strings.TrimSpace(part)
			if entry == "" {
				continue
			}
			if strings.Contains(entry, "/") {
				if _, _, err := net.ParseCIDR(entry); err != nil {
					return nil, fmt.Errorf("不是合法的 CIDR：%s", entry)
				}
			} else if net.ParseIP(entry) == nil {
				return nil, fmt.Errorf("不是合法的 IP 地址：%s", entry)
			}
			if seen[entry] {
				continue
			}
			seen[entry] = true
			out = append(out, entry)
			if len(out) > maxLanBypass {
				return nil, fmt.Errorf("免密来源最多 %d 条", maxLanBypass)
			}
		}
	}
	return out, nil
}

func validate(s *Settings) error {
	s.UploadLimitMbps = strings.TrimSpace(s.UploadLimitMbps)
	if !mbpsRe.MatchString(s.UploadLimitMbps) {
		return fmt.Errorf("限速必须是 0-999999 之间的整数")
	}
	s.UploadLimitDomains = strings.TrimSpace(s.UploadLimitDomains)
	if len(s.UploadLimitDomains) > 2000 {
		return fmt.Errorf("限速域名列表过长")
	}
	if !domainRe.MatchString(s.UploadLimitDomains) {
		return fmt.Errorf("限速域名只能包含字母、数字、点、冒号、斜杠、连字符、逗号和空格")
	}
	list, err := normalizeLanBypass(s.LanBypass)
	if err != nil {
		return err
	}
	s.LanBypass = list
	return nil
}

// defaultGateway 读取容器的默认网关（Docker 网桥地址）。
// NAS 本机与 fnConnect 远程访问都以这个地址进入容器，
// 免密白名单必须先排除它，否则「局域网免密」会把远程访问一并放开。
func defaultGateway() string {
	data, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[0] == "Iface" || fields[1] != "00000000" {
			continue
		}
		gw, err := strconv.ParseUint(fields[2], 16, 32)
		if err != nil || gw == 0 {
			continue
		}
		return net.IPv4(byte(gw), byte(gw>>8), byte(gw>>16), byte(gw>>24)).String()
	}
	return ""
}

func writeLanBypass(list []string) error {
	var b bytes.Buffer
	// nginx 的 allow/deny 按出现顺序取第一条匹配，网关必须排在用户白名单之前
	if gw := defaultGateway(); gw != "" {
		fmt.Fprintf(&b, "deny %s;\n", gw)
	}
	for _, entry := range list {
		fmt.Fprintf(&b, "allow %s;\n", entry)
	}
	tmp := lanBypassPath + ".tmp"
	if err := os.WriteFile(tmp, b.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, lanBypassPath)
}

func reloadNginx() error {
	data, err := os.ReadFile(nginxPidPath)
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return fmt.Errorf("nginx pid 无效")
	}
	return syscall.Kill(pid, syscall.SIGHUP)
}

func (s *Server) stopTc() {
	if s.tcCmd != nil && s.tcCmd.Process != nil {
		_ = s.tcCmd.Process.Kill()
		if s.tcDone != nil {
			<-s.tcDone
		}
	}
	s.tcCmd = nil
	s.tcDone = nil
	// 清掉残留规则，避免旧限速继续生效；没有规则时 tc 会报错，这里不需要提示
	_ = exec.Command("tc", "qdisc", "del", "dev", s.tcDev, "root").Run()
}

func (s *Server) applyTc() {
	s.stopTc()
	if s.settings.UploadLimitMbps == "0" || s.settings.UploadLimitDomains == "" {
		// 旧的状态文件会让面板显示过期数据，关闭限速时一并删除
		_ = os.Remove(tcStatusPath)
		log.Printf("未启用上行限速")
		return
	}
	logFile, err := os.OpenFile(tcLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.Printf("打开限速日志失败：%v", err)
		return
	}
	cmd := exec.Command(tcScript, s.settings.UploadLimitMbps, s.settings.UploadLimitDomains, s.tcDev)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		log.Printf("启动限速脚本失败：%v", err)
		_ = logFile.Close()
		return
	}
	done := make(chan struct{})
	s.tcCmd = cmd
	s.tcDone = done
	go func() {
		_ = cmd.Wait()
		_ = logFile.Close()
		close(done)
	}()
	log.Printf("已应用上行限速 %s Mbps", s.settings.UploadLimitMbps)
}

func (s *Server) writeRuntime() {
	payload := map[string]any{
		"direct_port":          envOr("DIRECT_PORT", ""),
		"upload_limit_mbps":    s.settings.UploadLimitMbps,
		"upload_limit_domains": s.settings.UploadLimitDomains,
		"lan_bypass":           s.settings.LanBypass,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	tmp := runtimePath + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err == nil {
		_ = os.Rename(tmp, runtimePath)
	}
}

func (s *Server) applyAll() error {
	if err := writeLanBypass(s.settings.LanBypass); err != nil {
		return fmt.Errorf("写入免密白名单失败：%w", err)
	}
	if err := reloadNginx(); err != nil {
		log.Printf("重载 nginx 失败（免密白名单可能未立即生效）：%v", err)
	}
	s.applyTc()
	s.writeRuntime()
	return nil
}

func readTcStatus() map[string]any {
	data, err := os.ReadFile(tcStatusPath)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil
	}
	return out
}

// ---- 容器网速 ----

type netCounters struct {
	rx uint64
	tx uint64
}

type netPoint struct {
	At int64 `json:"t"`
	Rx int64 `json:"rx"`
	Tx int64 `json:"tx"`
}

// netMonitor 每秒读取一次 /proc/net/dev，统计容器网卡的实时速率与最近 60 秒曲线。
type netMonitor struct {
	mu      sync.Mutex
	iface   string
	last    netCounters
	lastAt  time.Time
	started bool
	rxRate  int64
	txRate  int64
	history []netPoint
}

// readNetCounters 汇总除回环以外的所有网卡计数，容器通常只有一块网卡。
func readNetCounters() (netCounters, string, error) {
	data, err := os.ReadFile(netDevPath)
	if err != nil {
		return netCounters{}, "", err
	}
	var total netCounters
	iface := ""
	for i, line := range strings.Split(string(data), "\n") {
		if i < 2 {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		if name == "" || name == "lo" {
			continue
		}
		fields := strings.Fields(parts[1])
		if len(fields) < 9 {
			continue
		}
		rx, errRx := strconv.ParseUint(fields[0], 10, 64)
		tx, errTx := strconv.ParseUint(fields[8], 10, 64)
		if errRx != nil || errTx != nil {
			continue
		}
		total.rx += rx
		total.tx += tx
		if iface == "" {
			iface = name
		}
	}
	return total, iface, nil
}

func newNetMonitor() *netMonitor {
	return &netMonitor{history: []netPoint{}}
}

func (m *netMonitor) sample() {
	cur, iface, err := readNetCounters()
	if err != nil {
		return
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.iface = iface
	if m.started {
		dt := now.Sub(m.lastAt).Seconds()
		if dt > 0 {
			var rx, tx int64
			if cur.rx >= m.last.rx {
				rx = int64(float64(cur.rx-m.last.rx) / dt)
			}
			if cur.tx >= m.last.tx {
				tx = int64(float64(cur.tx-m.last.tx) / dt)
			}
			m.rxRate, m.txRate = rx, tx
			m.history = append(m.history, netPoint{At: now.Unix(), Rx: rx, Tx: tx})
			if len(m.history) > netHistoryLen {
				m.history = m.history[len(m.history)-netHistoryLen:]
			}
		}
	}
	m.last, m.lastAt, m.started = cur, now, true
}

func (m *netMonitor) start() {
	m.sample()
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for range ticker.C {
			m.sample()
		}
	}()
}

func (m *netMonitor) payload() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	history := make([]netPoint, len(m.history))
	copy(history, m.history)
	return map[string]any{
		"iface":    m.iface,
		"interval": 1,
		"rx_bps":   m.rxRate,
		"tx_bps":   m.txRate,
		"rx_total": m.last.rx,
		"tx_total": m.last.tx,
		"history":  history,
	}
}

func (s *Server) handleNet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	writeJSON(w, http.StatusOK, s.net.payload())
}
func writeJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) statePayload() map[string]any {
	s.mu.Lock()
	settings := s.settings
	s.mu.Unlock()
	return map[string]any{
		"settings":        settings,
		"tc":              readTcStatus(),
		"direct_port":     envOr("DIRECT_PORT", ""),
		"lan_bypass":      settings.LanBypass,
		"bypass_excluded": defaultGateway(),
		"btools_ready":    btoolsReady(),
		// 应用设置里的限速值：面板值与它不同也不会被覆盖，除非应用设置本身改了
		"app_limit_mbps":    envOr("UPLOAD_LIMIT_MBPS", ""),
		"app_limit_domains": envOr("UPLOAD_LIMIT_DOMAINS", ""),
		"record":            recordPayload(),
	}
}

func btoolsReady() bool {
	conn, err := net.DialTimeout("tcp", btoolsAddr, 800*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.statePayload())
	case http.MethodPut:
		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			writeError(w, http.StatusBadRequest, "读取请求失败")
			return
		}
		var next Settings
		if err := json.Unmarshal(body, &next); err != nil {
			writeError(w, http.StatusBadRequest, "请求格式不正确")
			return
		}
		if err := validate(&next); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.mu.Lock()
		s.settings = next
		err = saveSettings(next)
		applyErr := s.applyAll()
		s.mu.Unlock()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "保存设置失败："+err.Error())
			return
		}
		if applyErr != nil {
			writeError(w, http.StatusInternalServerError, applyErr.Error())
			return
		}
		writeJSON(w, http.StatusOK, s.statePayload())
	default:
		writeError(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"btools_ready": btoolsReady(),
		"btools_addr":  btoolsAddr,
		"tc":           readTcStatus(),
	})
}

type logFileInfo struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
}

func listLogFiles() ([]logFileInfo, error) {
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return nil, err
	}
	out := []logFileInfo{}
	for _, e := range entries {
		if e.IsDir() || !logNameRe.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, logFileInfo{
			Name:     e.Name(),
			Size:     info.Size(),
			Modified: info.ModTime().Format("2006-01-02 15:04:05"),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified > out[j].Modified })
	return out, nil
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	files, err := listLogFiles()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取日志目录失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func resolveLogPath(name string) (string, error) {
	if name == "" || !logNameRe.MatchString(name) || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("日志文件名不合法")
	}
	full := filepath.Join(logDir, name)
	if filepath.Dir(full) != logDir {
		return "", fmt.Errorf("日志文件名不合法")
	}
	if _, err := os.Stat(full); err != nil {
		return "", fmt.Errorf("日志文件不存在")
	}
	return full, nil
}

func tailFile(path string, lines int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	var start int64
	if st.Size() > maxLogRead {
		start = st.Size() - maxLogRead
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return "", err
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	if start > 0 {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n"), nil
}

func (s *Server) handleLogTail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	name := r.URL.Query().Get("file")
	if name == "" {
		files, err := listLogFiles()
		if err != nil || len(files) == 0 {
			writeError(w, http.StatusNotFound, "没有日志文件")
			return
		}
		name = files[0].Name
	}
	full, err := resolveLogPath(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	lines := 500
	if v := r.URL.Query().Get("lines"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 20000 {
			lines = n
		}
	}
	text, err := tailFile(full, lines)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取日志失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": name, "lines": lines, "content": text})
}

func (s *Server) handleLogDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	full, err := resolveLogPath(r.URL.Query().Get("file"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filepath.Base(full)+"\"")
	http.ServeFile(w, r, full)
}

type fileInfo struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
}

type dirInfo struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Files int64  `json:"files"`
}

func (s *Server) handleStorage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	var total int64
	var count int64
	largest := []fileInfo{}
	recent := []fileInfo{}
	dirs := map[string]*dirInfo{}

	err := filepath.WalkDir(recordDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(recordDir, path)
		if err != nil {
			return nil
		}
		total += info.Size()
		count++
		fi := fileInfo{
			Name:     d.Name(),
			Path:     rel,
			Size:     info.Size(),
			Modified: info.ModTime().Format("2006-01-02 15:04:05"),
		}
		largest = append(largest, fi)
		recent = append(recent, fi)
		top := strings.SplitN(rel, string(os.PathSeparator), 2)[0]
		if top == rel {
			top = "（根目录）"
		}
		if dirs[top] == nil {
			dirs[top] = &dirInfo{Name: top}
		}
		dirs[top].Size += info.Size()
		dirs[top].Files++
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "统计录制目录失败："+err.Error())
		return
	}

	sort.Slice(largest, func(i, j int) bool { return largest[i].Size > largest[j].Size })
	if len(largest) > 20 {
		largest = largest[:20]
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i].Modified > recent[j].Modified })
	if len(recent) > 10 {
		recent = recent[:10]
	}
	dirList := []dirInfo{}
	for _, d := range dirs {
		dirList = append(dirList, *d)
	}
	sort.Slice(dirList, func(i, j int) bool { return dirList[i].Size > dirList[j].Size })

	var fs syscall.Statfs_t
	var fsTotal, fsFree uint64
	if err := syscall.Statfs(recordDir, &fs); err == nil {
		fsTotal = fs.Blocks * uint64(fs.Bsize)
		fsFree = fs.Bavail * uint64(fs.Bsize)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"record":      recordPayload(),
		"path":        recordDir,
		"file_count":  count,
		"total_bytes": total,
		"fs_total":    fsTotal,
		"fs_free":     fsFree,
		"largest":     largest,
		"recent":      recent,
		"dirs":        dirList,
	})
}

func main() {
	srv := &Server{
		settings: loadSettings(),
		tcDev:    envOr("TC_DEV", "eth0"),
		net:      newNetMonitor(),
	}
	srv.net.start()

	// 先落地免密白名单与运行时信息，保证 nginx 启动时 include 的文件存在
	if err := writeLanBypass(srv.settings.LanBypass); err != nil {
		log.Printf("写入免密白名单失败：%v", err)
	}
	srv.mu.Lock()
	srv.applyTc()
	srv.writeRuntime()
	srv.mu.Unlock()

	mux := http.NewServeMux()
	mux.HandleFunc("/settings", srv.handleSettings)
	mux.HandleFunc("/status", srv.handleStatus)
	mux.HandleFunc("/logs", srv.handleLogs)
	mux.HandleFunc("/logs/tail", srv.handleLogTail)
	mux.HandleFunc("/logs/download", srv.handleLogDownload)
	mux.HandleFunc("/storage", srv.handleStorage)
	mux.HandleFunc("/net", srv.handleNet)
	// bgo 内置更新使用的版本源（VERSION_API_URL 指到这里，见 docker-compose.yaml）
	mux.HandleFunc("/api/versions", handleVersions)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-stop
		log.Printf("收到退出信号，停止限速子进程")
		srv.mu.Lock()
		srv.stopTc()
		srv.mu.Unlock()
		_ = httpSrv.Close()
	}()

	log.Printf("paneld 监听 %s", listenAddr)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("paneld 启动失败：%v", err)
	}
}
