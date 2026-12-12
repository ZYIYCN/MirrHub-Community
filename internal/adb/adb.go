package adb

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Device struct {
	Serial  string `json:"serial"`
	State   string `json:"state"`
	Model   string `json:"model,omitempty"`
	Product string `json:"product,omitempty"`
}

type Client struct {
	path      string
	helperJar string
	serverMu  sync.Mutex
}

type MDNSService struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Kind     string `json:"kind"`
}

func New(path, helperJar string) *Client { return &Client{path: path, helperJar: helperJar} }

// Prepare starts and verifies the ADB server before callers begin concurrent
// device monitoring. This is particularly important during Windows logon:
// track-devices and the first inventory poll otherwise race to start the same
// daemon while the USB stack is still settling.
func (c *Client) Prepare(ctx context.Context) error {
	c.serverMu.Lock()
	defer c.serverMu.Unlock()

	var lastErr error
	for attempt := 0; attempt < 6; attempt++ {
		commandCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		output, err := commandContext(commandCtx, c.path, "start-server").CombinedOutput()
		cancel()
		if err == nil {
			verifyCtx, verifyCancel := context.WithTimeout(ctx, 4*time.Second)
			verifyOutput, verifyErr := commandContext(verifyCtx, c.path, "devices", "-l").CombinedOutput()
			verifyCancel()
			if verifyErr == nil {
				return nil
			}
			lastErr = fmt.Errorf("verify ADB server: %w: %s", verifyErr, strings.TrimSpace(string(verifyOutput)))
		} else {
			lastErr = fmt.Errorf("start ADB server: %w: %s", err, strings.TrimSpace(string(output)))
		}

		if attempt == 1 {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = commandContext(cleanupCtx, c.path, "kill-server").CombinedOutput()
			cleanupCancel()
		}
		delay := time.Duration(attempt+1) * 350 * time.Millisecond
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("prepare ADB server: %w", ctx.Err())
		case <-timer.C:
		}
	}
	return lastErr
}

func (c *Client) List(ctx context.Context) ([]Device, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := commandContext(ctx, c.path, "devices", "-l").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("adb devices failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return parseDeviceList(string(output)), nil
}

func parseDeviceList(output string) []Device {
	lines := strings.Split(output, "\n")
	devices := make([]Device, 0, len(lines))
	for _, line := range lines {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 || fields[0] == "List" || strings.HasPrefix(fields[0], "*") {
			continue
		}
		device := Device{Serial: fields[0], State: fields[1]}
		for _, field := range fields[2:] {
			key, value, ok := strings.Cut(field, ":")
			if !ok {
				continue
			}
			switch key {
			case "model":
				device.Model = strings.ReplaceAll(value, "_", " ")
			case "product":
				device.Product = value
			}
		}
		devices = append(devices, device)
	}
	return devices
}

// TrackDevices delivers complete ADB device snapshots and restarts the tracker if adb exits.
func (c *Client) TrackDevices(ctx context.Context, onUpdate func([]Device)) {
	for ctx.Err() == nil {
		cmd := commandContext(ctx, c.path, "track-devices", "-l")
		stdout, err := cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err == nil {
			scanner := bufio.NewScanner(stdout)
			var snapshot strings.Builder
			hasHeader := false
			for scanner.Scan() {
				line := scanner.Text()
				if strings.TrimSpace(line) == "" {
					if hasHeader {
						onUpdate(parseDeviceList(snapshot.String()))
						snapshot.Reset()
						hasHeader = false
					}
					continue
				}
				if strings.HasPrefix(strings.TrimSpace(line), "List of devices attached") {
					if hasHeader {
						onUpdate(parseDeviceList(snapshot.String()))
						snapshot.Reset()
					}
					hasHeader = true
				}
				if hasHeader {
					snapshot.WriteString(line)
					snapshot.WriteByte('\n')
				}
			}
			if hasHeader {
				onUpdate(parseDeviceList(snapshot.String()))
			}
			_ = cmd.Wait()
		}
		if ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		case <-timer.C:
		}
	}
}

func (c *Client) Discover(ctx context.Context) ([]MDNSService, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	output, err := commandContext(ctx, c.path, "mdns", "services").CombinedOutput()
	services := parseMDNSServices(string(output))
	active, activeErr := discoverMDNS(ctx)
	if err != nil && activeErr != nil && len(services) == 0 {
		return nil, fmt.Errorf("ADB mDNS discovery failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if activeErr != nil && len(services) == 0 {
		return nil, activeErr
	}
	return mergeMDNSServices(services, active), nil
}

func mergeMDNSServices(groups ...[]MDNSService) []MDNSService {
	result := make([]MDNSService, 0)
	seen := make(map[string]bool)
	for _, group := range groups {
		for _, service := range group {
			key := service.Kind + "|" + service.Endpoint
			if seen[key] {
				continue
			}
			seen[key] = true
			result = append(result, service)
		}
	}
	return result
}

func parseMDNSServices(output string) []MDNSService {
	var services []MDNSService
	seen := make(map[string]bool)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		serviceIndex := -1
		for index, field := range fields[:len(fields)-1] {
			if strings.HasPrefix(field, "_adb-tls-pairing._tcp") || strings.HasPrefix(field, "_adb-tls-connect._tcp") {
				serviceIndex = index
				break
			}
		}
		if serviceIndex < 0 {
			continue
		}
		serviceType, endpoint := fields[serviceIndex], fields[len(fields)-1]
		if _, _, err := net.SplitHostPort(endpoint); err != nil {
			continue
		}
		if seen[serviceType+"|"+endpoint] {
			continue
		}
		seen[serviceType+"|"+endpoint] = true
		kind := "connect"
		if strings.HasPrefix(serviceType, "_adb-tls-pairing._tcp") {
			kind = "pairing"
		}
		name := serviceType
		if serviceIndex > 0 {
			name = fields[0]
		}
		services = append(services, MDNSService{Name: name, Endpoint: endpoint, Kind: kind})
	}
	return services
}

func (c *Client) Pair(ctx context.Context, endpoint, code string) error {
	if _, _, err := net.SplitHostPort(endpoint); err != nil {
		return fmt.Errorf("invalid ADB pairing endpoint")
	}
	code = strings.TrimSpace(code)
	if len(code) < 4 || len(code) > 12 {
		return fmt.Errorf("pairing code must contain 4 to 12 digits")
	}
	for _, char := range code {
		if char < '0' || char > '9' {
			return fmt.Errorf("pairing code must contain only digits")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	output, err := commandContext(ctx, c.path, "pair", endpoint, code).CombinedOutput()
	if err != nil || !strings.Contains(strings.ToLower(string(output)), "successfully paired") {
		return fmt.Errorf("ADB pairing failed: %s", strings.TrimSpace(string(output)))
	}
	return nil
}

func (c *Client) Connect(ctx context.Context, endpoint string) error {
	if _, _, err := net.SplitHostPort(endpoint); err != nil {
		return fmt.Errorf("invalid ADB connect endpoint")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	output, err := commandContext(ctx, c.path, "connect", endpoint).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ADB connect failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	message := strings.ToLower(string(output))
	if strings.Contains(message, "failed") || strings.Contains(message, "cannot") {
		return fmt.Errorf("ADB connect failed: %s", strings.TrimSpace(string(output)))
	}
	return nil
}

func (c *Client) Disconnect(ctx context.Context, serial string) error {
	if serial == "" || strings.ContainsAny(serial, "\x00\r\n") {
		return fmt.Errorf("invalid ADB serial")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	output, err := commandContext(ctx, c.path, "disconnect", serial).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ADB disconnect failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func (c *Client) StartCapture(ctx context.Context, serial, sessionID string, display DisplayInfo, maxSize, bitrate, maxFPS int, audioEnabled bool, logStage func(string, time.Duration)) (*exec.Cmd, func(context.Context) (net.Conn, error), func(), error) {
	if serial == "" || strings.ContainsAny(serial, "\x00\r\n") {
		return nil, nil, nil, fmt.Errorf("invalid ADB serial")
	}
	if !isSessionID(sessionID) {
		return nil, nil, nil, fmt.Errorf("invalid capture session ID")
	}
	if c.helperJar == "" {
		return nil, nil, nil, fmt.Errorf("Android capture helper JAR path is not configured")
	}
	if info, err := os.Stat(c.helperJar); err != nil {
		return nil, nil, nil, fmt.Errorf("Android capture helper JAR is unavailable at %s: %w", c.helperJar, err)
	} else if info.IsDir() {
		return nil, nil, nil, fmt.Errorf("Android capture helper JAR path is a directory: %s", c.helperJar)
	}

	if display.Width <= 0 || display.Height <= 0 || display.LayerStack < 0 {
		return nil, nil, nil, fmt.Errorf("invalid persisted Android display configuration %dx%d (layer stack %d)", display.Width, display.Height, display.LayerStack)
	}
	stageStarted := time.Now()
	if err := c.stopCaptureHelpers(ctx, serial); err != nil {
		return nil, nil, nil, fmt.Errorf("stop stale Android capture helper: %w", err)
	}
	if logStage != nil {
		logStage("adb-stop-stale-helper", time.Since(stageStarted))
	}
	outputWidth, outputHeight, err := fitSize(display.Width, display.Height, maxSize, maxSize)
	if err != nil {
		return nil, nil, nil, err
	}
	remotePath := "/data/local/tmp/mirrhub-capture-" + sessionID + ".jar"
	diagnosticsPath := "/data/local/tmp/mirrhub-capture-" + sessionID + ".log"
	controlSocketName := "mirrhub-control-" + sessionID
	stageStarted = time.Now()
	pushOutput, err := commandContext(ctx, c.path, "-s", serial, "push", c.helperJar, remotePath).CombinedOutput()
	if logStage != nil {
		logStage("adb-push-helper", time.Since(stageStarted))
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("push Android capture helper: %w: %s", err, strings.TrimSpace(string(pushOutput)))
	}
	stageStarted = time.Now()
	forwardOutput, err := commandContext(ctx, c.path, "-s", serial, "forward", "tcp:0", "localabstract:"+controlSocketName).CombinedOutput()
	if logStage != nil {
		logStage("adb-forward-control", time.Since(stageStarted))
	}
	if err != nil {
		_, _ = commandContext(context.Background(), c.path, "-s", serial, "shell", "rm", "-f", remotePath).CombinedOutput()
		return nil, nil, nil, fmt.Errorf("create Android control forward: %w: %s", err, strings.TrimSpace(string(forwardOutput)))
	}
	localControlPort, err := strconv.Atoi(strings.TrimSpace(string(forwardOutput)))
	if err != nil || localControlPort <= 0 || localControlPort > 65535 {
		return nil, nil, nil, fmt.Errorf("ADB returned invalid local control port %q", strings.TrimSpace(string(forwardOutput)))
	}
	localControlEndpoint := fmt.Sprintf("tcp:%d", localControlPort)
	cleanup := func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = commandContext(cleanupCtx, c.path, "-s", serial, "forward", "--remove", localControlEndpoint).CombinedOutput()
		output, cleanupErr := commandContext(cleanupCtx, c.path, "-s", serial, "shell", "rm", "-f", remotePath, diagnosticsPath).CombinedOutput()
		if cleanupErr != nil {
			fmt.Printf("mirrhub: could not remove capture helper from device %s: %v: %s\n", serial, cleanupErr, strings.TrimSpace(string(output)))
		}
	}

	// Do not use `adb shell` for the encoded stream. On Windows, the shell-v2
	// transport can insert unframed bytes between large writes and corrupt the
	// length-prefixed H.264 records. `exec-out` provides a raw stdout channel.
	// It does not expose a separate remote stderr stream, so keep helper
	// diagnostics in a per-session device file and retrieve them separately.
	remoteCommand := strings.Join([]string{
		"CLASSPATH=" + remotePath,
		"app_process", "/", "com.mirrhub.capture.Main",
		fmt.Sprint(display.Width), fmt.Sprint(display.Height), fmt.Sprint(display.LayerStack),
		fmt.Sprint(outputWidth), fmt.Sprint(outputHeight), fmt.Sprint(bitrate), fmt.Sprint(maxFPS),
		strconv.FormatBool(audioEnabled),
		controlSocketName,
		"2>" + diagnosticsPath,
	}, " ")
	args := []string{"-s", serial, "exec-out", "sh", "-c", remoteCommand}
	cmd := commandContext(ctx, c.path, args...)
	connectControl := func(connectCtx context.Context) (net.Conn, error) {
		waitCtx, cancel := context.WithTimeout(connectCtx, 8*time.Second)
		defer cancel()
		endpoint := net.JoinHostPort("127.0.0.1", strconv.Itoa(localControlPort))
		deadline, _ := waitCtx.Deadline()
		var lastErr error
		for {
			connection, dialErr := (&net.Dialer{Timeout: 250 * time.Millisecond}).DialContext(waitCtx, "tcp", endpoint)
			if dialErr == nil {
				_ = connection.SetReadDeadline(deadline)
				handshake := make([]byte, 4)
				if _, handshakeErr := io.ReadFull(connection, handshake); handshakeErr == nil {
					if string(handshake) != "MHC1" {
						_ = connection.Close()
						return nil, fmt.Errorf("Android control channel returned an invalid handshake")
					}
					_ = connection.SetReadDeadline(time.Time{})
					return connection, nil
				} else {
					lastErr = handshakeErr
					_ = connection.Close()
				}
			} else {
				lastErr = dialErr
			}
			select {
			case <-waitCtx.Done():
				return nil, fmt.Errorf("connect Android control channel: %w (last error: %v)", waitCtx.Err(), lastErr)
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	return cmd, connectControl, cleanup, nil
}

// CaptureDiagnostics returns stderr written by the Android capture helper.
// The session ID is validated because it selects a device-side temporary file.
func (c *Client) CaptureDiagnostics(ctx context.Context, serial, sessionID string) string {
	if serial == "" || strings.ContainsAny(serial, "\x00\r\n") || !isSessionID(sessionID) {
		return ""
	}
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	path := "/data/local/tmp/mirrhub-capture-" + sessionID + ".log"
	output, err := commandContext(readCtx, c.path, "-s", serial, "shell", "cat", path).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

type androidProcess struct {
	pid  int
	ppid int
	args string
}

func (c *Client) stopCaptureHelpers(ctx context.Context, serial string) error {
	output, err := commandContext(ctx, c.path, "-s", serial, "shell", "ps", "-A", "-o", "PID,PPID,ARGS").CombinedOutput()
	if err != nil {
		// Old Android toolbox versions may not support custom ps columns. Capture
		// remains available there, but automatic orphan cleanup is unavailable.
		return nil
	}
	pids := captureHelperProcessIDs(string(output))
	if len(pids) == 0 {
		return nil
	}
	args := []string{"-s", serial, "shell", "kill"}
	for _, pid := range pids {
		args = append(args, strconv.Itoa(pid))
	}
	_, _ = commandContext(ctx, c.path, args...).CombinedOutput()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		output, err = commandContext(ctx, c.path, "-s", serial, "shell", "ps", "-A", "-o", "PID,PPID,ARGS").CombinedOutput()
		if err != nil || len(captureHelperProcessIDs(string(output))) == 0 {
			// Codec2 releases hardware resources asynchronously after the client exits.
			time.Sleep(300 * time.Millisecond)
			return nil
		}
	}
	return errors.New("capture helper did not exit within 2 seconds")
}

func captureHelperProcessIDs(output string) []int {
	processes := make([]androidProcess, 0)
	selected := make(map[int]bool)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 3 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		ppid, ppidErr := strconv.Atoi(fields[1])
		if pidErr != nil || ppidErr != nil || pid <= 1 {
			continue
		}
		args := strings.Join(fields[2:], " ")
		processes = append(processes, androidProcess{pid: pid, ppid: ppid, args: args})
		if strings.Contains(args, "com.mirrhub.capture.Main") ||
			(strings.Contains(args, "CLASSPATH=/data/local/tmp/") && strings.Contains(args, "-capture-") &&
				strings.Contains(args, "app_process") && strings.Contains(args, ".capture.Main")) {
			selected[pid] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, process := range processes {
			if selected[process.ppid] && !selected[process.pid] {
				selected[process.pid] = true
				changed = true
			}
		}
	}
	pids := make([]int, 0, len(selected))
	for pid := range selected {
		pids = append(pids, pid)
	}
	// Children are normally assigned larger PIDs; terminate them before shells.
	sort.Sort(sort.Reverse(sort.IntSlice(pids)))
	return pids
}

func isSessionID(value string) bool {
	if len(value) != 32 {
		return false
	}
	for _, char := range value {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}
