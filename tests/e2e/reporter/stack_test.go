//go:build e2e.integration && e2e.reporter && (linux || darwin)

package reporter_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type service struct {
	Name   string `json:"name"`
	PID    int    `json:"pid"`
	Marker string `json:"marker"`
}

// TestReporterFullStack uses the repository's four-validator development network.
// Only the reporters are Go binaries; stack.ts owns the existing TS relayer and reconciler.
func TestReporterFullStack(t *testing.T) {
	root, err := filepath.Abs("../../..")
	require.NoError(t, err)
	repo := filepath.Join(root, "contracts/solana")
	reporter, err := filepath.Abs(os.Getenv("REPORTER_GO_BIN"))
	require.NoError(t, err)
	require.NotEmpty(t, os.Getenv("REPORTER_GO_BIN"), "run make test-reporter-e2e")
	require.NotEmpty(t, os.Getenv("AKASH"), "run make test-reporter-e2e")
	for _, tool := range []string{"node", "solana-test-validator", "ps"} {
		_, err := exec.LookPath(tool)
		require.NoError(t, err)
	}

	cache := filepath.Join(root, ".cache/tests")
	require.NoError(t, os.MkdirAll(cache, 0o700))
	result, err := os.MkdirTemp(cache, "reporter-stack-")
	require.NoError(t, err)
	t.Logf("public results: %s", result)

	lock := filepath.Join(cache, "reporter-stack.lock")
	require.NoError(t, os.Mkdir(lock, 0o700), "another full-stack test owns the fixed development ports")
	clean := true
	t.Cleanup(func() {
		if clean {
			require.NoError(t, os.Remove(lock))
		}
	})
	rpc := testPort(t, "AKT_AKASH_RPC_PORT", 27657)
	grpc := testPort(t, "AKT_AKASH_GRPC_PORT", 9190)
	rest := testPort(t, "AKT_AKASH_REST_PORT", 1317)
	solana := testPort(t, "AKT_SOLANA_RPC_PORT", 18999)
	checkPorts(t, rpc, grpc, rest, solana)

	// A short unique name also fits the light client's chain-ID seed limit.
	name := fmt.Sprintf("e%02x", time.Now().UnixNano()&0xff)
	run := filepath.Join(root, ".cache/solana/run/testnetify-stack-v2-"+name)
	_, err = os.Stat(run)
	require.ErrorIs(t, err, os.ErrNotExist)
	t.Setenv("AKT_LOCAL_RUN", name)
	t.Setenv("AKT_LOCAL_PROFILE", "testnetify")
	t.Setenv("NODE_SINK_DIR", root)
	t.Setenv("REPORTER_GO_BIN", reporter)
	// The existing launcher enables node 0's gRPC endpoint with this option.
	t.Setenv("AKT_TEAM_API", "1")
	t.Setenv("AKT_SOLANA_LEDGER_SHREDS", "100000")
	// Faster local slots keep finality within the reporter's unchanged age limit.
	t.Setenv("AKT_SOLANA_TICKS_PER_SLOT", "8")
	for key, value := range map[string]int{
		"AKT_AKASH_RPC_PORT":  rpc,
		"AKT_AKASH_GRPC_PORT": grpc,
		"AKT_AKASH_REST_PORT": rest,
		"AKT_SOLANA_RPC_PORT": solana,
	} {
		t.Setenv(key, strconv.Itoa(value))
	}
	temporary := filepath.Join(result, "tmp")
	require.NoError(t, os.Mkdir(temporary, 0o700))
	t.Setenv("TMPDIR", temporary)

	bounded, cancel := context.WithTimeout(t.Context(), 35*time.Minute)
	defer cancel()
	ctx, fail := context.WithCancelCause(bounded)
	defer fail(nil)
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			var stat syscall.Statfs_t
			if err := syscall.Statfs(root, &stat); err != nil {
				fail(err)
				return
			}
			if stat.Bavail*uint64(stat.Bsize) < 8<<30 {
				fail(fmt.Errorf("less than 8 GiB free; stopping disposable stack"))
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	defer func() {
		fail(nil)
		<-monitorDone
	}()
	type childProcess struct {
		command *exec.Cmd
		done    chan error
	}
	var restarted []childProcess
	var reporterLogs []*os.File
	t.Cleanup(func() {
		for _, child := range restarted {
			if err := stopService(service{
				PID:    child.command.Process.Pid,
				Marker: run,
			}); err != nil {
				t.Errorf("restarted reporter cleanup: %v", err)
				clean = false
			}
			select {
			case err := <-child.done:
				if err != nil {
					t.Errorf("reporter shutdown: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Error("reporter child was not reaped")
				clean = false
			}
		}
		for _, log := range reporterLogs {
			_ = log.Close()
		}
		entries, err := readServices(run)
		if err != nil && !os.IsNotExist(err) {
			t.Errorf("read cleanup inventory: %v", err)
			clean = false
		}
		for i := len(entries) - 1; i >= 0; i-- {
			if err := stopService(entries[i]); err != nil {
				t.Errorf("%s cleanup: %v", entries[i].Name, err)
				clean = false
			}
		}
		for _, entry := range entries {
			copyPublic(t, filepath.Join(run, entry.Name+".log"), filepath.Join(result, entry.Name+".log"))
		}
		if clean {
			require.NoError(t, os.RemoveAll(run))
			require.NoError(t, os.RemoveAll(temporary))
		} else {
			t.Errorf("cleanup incomplete; private runtime retained at %s (do not upload)", run)
		}
	})

	runNode(t, ctx, repo, result, "startup", "local/stack.ts", "up")
	entries, err := readServices(run)
	require.NoError(t, err)
	services := make(map[string]bool)
	for _, entry := range entries {
		if entry.Name != "testnetify" {
			services[entry.Name] = true
		}
	}
	require.Equal(t, map[string]bool{
		"akash":      true,
		"akash1":     true,
		"akash2":     true,
		"akash3":     true,
		"solana":     true,
		"relayer":    true,
		"reporter0":  true,
		"reporter1":  true,
		"reporter2":  true,
		"reconciler": true,
	}, services)
	checkValidators(t, ctx, rpc, "akash-bridge-v2-testnetify-"+name+"-1")
	var reporters []service
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name, "reporter") {
			args, err := exec.Command("ps", "-p", fmt.Sprint(entry.PID), "-o", "args=").Output()
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(strings.TrimSpace(string(args)), reporter+" start --home "), "must run the compiled Go reporter")
			reporters = append(reporters, entry)
		}
	}
	require.Len(t, reporters, 3)

	for round := 0; round < 2; round++ {
		if round == 1 {
			// The first cohort is terminal before restart; no competing signer uses these keys.
			for _, entry := range reporters {
				require.NoError(t, stopService(entry))
				log, err := os.OpenFile(filepath.Join(result, entry.Name+"-restart.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
				require.NoError(t, err)
				reporterLogs = append(reporterLogs, log)
				child := exec.Command(reporter, "start", "--home", entry.Marker)
				child.Dir = repo
				child.Stdout, child.Stderr = log, log
				child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				require.NoError(t, child.Start())
				done := make(chan error, 1)
				go func() {
					done <- child.Wait()
					close(done)
				}()
				restarted = append(restarted, childProcess{
					command: child,
					done:    done,
				})
			}
		}
		label := fmt.Sprintf("mint-refund-%d", round)
		runNode(t, ctx, repo, result, label, "local/demo.ts")
		data, err := os.ReadFile(filepath.Join(run, "demo-result.json"))
		require.NoError(t, err)
		var receipt struct {
			Locked  string `json:"lockedUakt"`
			Supply  string `json:"solanaSupplyUakt"`
			Results []struct {
				Outcome string `json:"outcome"`
			} `json:"results"`
		}
		require.NoError(t, json.Unmarshal(data, &receipt))
		require.Equal(t, fmt.Sprint((round+1)*10_000_000), receipt.Locked)
		require.Equal(t, receipt.Locked, receipt.Supply)
		outcomes := make(map[string]int)
		for _, entry := range receipt.Results {
			outcomes[entry.Outcome]++
		}
		require.Equal(t, 1, outcomes["minted"])
		require.Equal(t, 1, outcomes["refunded"])
		require.NoError(t, os.WriteFile(filepath.Join(result, label+".json"), data, 0o600))
	}
	checkValidators(t, ctx, rpc, "akash-bridge-v2-testnetify-"+name+"-1")
	for _, child := range restarted {
		select {
		case err := <-child.done:
			t.Fatalf("reporter exited before owned shutdown: %v", err)
		default:
		}
	}
}

func runNode(t *testing.T, ctx context.Context, repo, result, label string, args ...string) {
	t.Helper()
	log, err := os.OpenFile(filepath.Join(result, label+".log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	defer log.Close()
	cmd := exec.CommandContext(ctx, "node", append([]string{"--import", "tsx"}, args...)...)
	cmd.Dir = repo
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	require.NoError(t, cmd.Run(), "see %s.log; cancellation: %v", label, context.Cause(ctx))
}

func readServices(run string) ([]service, error) {
	data, err := os.ReadFile(filepath.Join(run, "processes.json"))
	if err != nil {
		return nil, err
	}
	var entries []service
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.PID <= 1 || !strings.HasPrefix(entry.Marker, run+string(os.PathSeparator)) {
			return nil, fmt.Errorf("invalid owned service: %s", entry.Name)
		}
	}
	return entries, nil
}

func stopService(entry service) error {
	if err := syscall.Kill(-entry.PID, 0); err == syscall.ESRCH {
		return nil
	} else if err != nil {
		return err
	}
	args, err := exec.Command("ps", "-p", fmt.Sprint(entry.PID), "-o", "args=").Output()
	if err != nil || !strings.Contains(string(args), entry.Marker) {
		if syscall.Kill(-entry.PID, 0) == syscall.ESRCH {
			return nil
		}
		return fmt.Errorf("process group %d still exists but ownership cannot be confirmed", entry.PID)
	}
	if err := syscall.Kill(-entry.PID, syscall.SIGTERM); err != nil && err != syscall.ESRCH {
		return err
	}
	grace := 30 * time.Second
	if entry.Name == "relayer" {
		grace = 3 * time.Minute
	}
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-entry.PID, 0); err == syscall.ESRCH {
			return nil
		} else if err != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("owned process group %d did not exit", entry.PID)
}

func copyPublic(t *testing.T, source, destination string) {
	t.Helper()
	data, err := os.ReadFile(source)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Errorf("read public log: %v", err)
		return
	}
	if err := os.WriteFile(destination, data, 0o600); err != nil {
		t.Errorf("write public log: %v", err)
	}
}

func checkPorts(t *testing.T, rpc, grpc, rest, solana int) {
	t.Helper()
	ports := []int{solana, solana + 1}
	for i := 0; i < 4; i++ {
		ports = append(ports, rpc-1+i*10, rpc+i*10, grpc+i*10, rest+i*10)
	}
	for port := 18900; port <= 18950; port++ {
		ports = append(ports, port)
	}
	for _, port := range ports {
		address := fmt.Sprintf("127.0.0.1:%d", port)
		listener, err := net.Listen("tcp", address)
		require.NoError(t, err, "development port occupied: %s", address)
		require.NoError(t, listener.Close())
		packet, err := net.ListenPacket("udp", address)
		require.NoError(t, err, "development UDP port occupied: %s", address)
		require.NoError(t, packet.Close())
	}
}

func TestReporterProcessCleanup(t *testing.T) {
	cache, err := filepath.Abs("../../../.cache/tests")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(cache, 0o700))
	marker, err := os.MkdirTemp(cache, "reporter-child-")
	require.NoError(t, err)
	defer os.RemoveAll(marker)
	child := exec.Command("/bin/sh", "-c", `trap 'exit 0' TERM; while :; do sleep 0.1; done`, marker)
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, child.Start())
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	t.Cleanup(func() {
		_ = syscall.Kill(-child.Process.Pid, syscall.SIGKILL)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("inert child was not reaped")
		}
	})
	require.Error(t, stopService(service{
		PID:    child.Process.Pid,
		Marker: marker + "/wrong-owner",
	}))
	require.NoError(t, stopService(service{
		PID:    child.Process.Pid,
		Marker: marker,
	}))
	require.Equal(t, syscall.ESRCH, syscall.Kill(-child.Process.Pid, 0))
}

func checkValidators(t *testing.T, ctx context.Context, rpc int, chain string) {
	t.Helper()
	heights := make([]int64, 4)
	for i := range heights {
		var status struct {
			Result struct {
				NodeInfo struct {
					Network string `json:"network"`
				} `json:"node_info"`
				SyncInfo struct {
					Height     string `json:"latest_block_height"`
					CatchingUp bool   `json:"catching_up"`
				} `json:"sync_info"`
			} `json:"result"`
		}
		readComet(t, ctx, rpc+i*10, "status", &status)
		require.Equal(t, chain, status.Result.NodeInfo.Network)
		require.False(t, status.Result.SyncInfo.CatchingUp)
		height, err := strconv.ParseInt(status.Result.SyncInfo.Height, 10, 64)
		require.NoError(t, err)
		require.Positive(t, height)
		heights[i] = height
	}
	height := heights[0]
	for _, other := range heights {
		height = min(height, other)
	}
	var hash string
	for i, latest := range heights {
		require.LessOrEqual(t, latest-height, int64(2), "validator lag")
		var block struct {
			Result struct {
				BlockID struct {
					Hash string `json:"hash"`
				} `json:"block_id"`
			} `json:"result"`
		}
		readComet(t, ctx, rpc+i*10, fmt.Sprintf("block?height=%d", height), &block)
		require.NotEmpty(t, block.Result.BlockID.Hash)
		if i == 0 {
			hash = block.Result.BlockID.Hash
		}
		require.Equal(t, hash, block.Result.BlockID.Hash, "validators disagree on a committed block")
		var validators struct {
			Result struct {
				Total string `json:"total"`
			} `json:"result"`
		}
		readComet(t, ctx, rpc+i*10, fmt.Sprintf("validators?height=%d", height), &validators)
		require.Equal(t, "4", validators.Result.Total)
	}
}

func readComet(t *testing.T, ctx context.Context, port int, path string, value any) {
	t.Helper()
	url := fmt.Sprintf("http://127.0.0.1:%d/%s", port, path)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)
	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.NoError(t, json.NewDecoder(response.Body).Decode(value))
}

func testPort(t *testing.T, name string, fallback int) int {
	t.Helper()
	if text := os.Getenv(name); text != "" {
		value, err := strconv.Atoi(text)
		require.NoError(t, err)
		require.Greater(t, value, 1025)
		require.Less(t, value, 65400)
		return value
	}
	return fallback
}
