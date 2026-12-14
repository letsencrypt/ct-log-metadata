// Command check-log-lists checks that sunlight loads every log in each given
// log lists.
package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: check-log-lists LIST...")
		os.Exit(2)
	}
	failed := false
	for _, list := range os.Args[1:] {
		n, err := check(list)
		if err != nil {
			fmt.Fprintf(os.Stderr, "::error::%s: %v\n", list, err)
			failed = true
			continue
		}
		fmt.Printf("%s: sunlight loaded all %d logs\n", list, n)
	}
	if failed {
		os.Exit(1)
	}
}

// check runs Sunlight against list, and returns the number of logs it loaded.
func check(list string) (int, error) {
	data, err := os.ReadFile(list)
	if err != nil {
		return 0, err
	}
	want := 0
	for line := range strings.Lines(string(data)) {
		if strings.HasPrefix(strings.TrimSpace(line), "vkey ") {
			want++
		}
	}

	dir, err := os.MkdirTemp("", "check-log-lists")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "list.txt"), data, 0o644); err != nil {
		return 0, err
	}
	seed := make([]byte, 32)
	rand.Read(seed)
	if err := os.WriteFile(filepath.Join(dir, "seed.bin"), seed, 0o600); err != nil {
		return 0, err
	}
	if out, err := exec.Command("sqlite3", filepath.Join(dir, "checkpoints.db"),
		"CREATE TABLE checkpoints (logID BLOB PRIMARY KEY, body BLOB NOT NULL) STRICT").CombinedOutput(); err != nil {
		return 0, fmt.Errorf("create checkpoints database: %v: %s", err, out)
	}
	addr, err := freeAddr()
	if err != nil {
		return 0, err
	}
	config := fmt.Sprintf(`listen: [%q]
checkpoints: checkpoints.db
witness:
  name: example.com/witness
  submissionprefix: https://localhost/witness
  monitoringprefix: https://localhost/monitoring
  secret: seed.bin
  localdirectory: data
  mirrorname: example.com/mirror
  mirrorloglists: [list.txt]
`, addr)
	if err := os.WriteFile(filepath.Join(dir, "sunlight.yaml"), []byte(config), 0o644); err != nil {
		return 0, err
	}

	var stderr bytes.Buffer
	cmd := exec.Command("sunlight", "-c", "sunlight.yaml")
	cmd.Dir = dir
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	var waitErr error
	exited := make(chan struct{})
	go func() { waitErr = cmd.Wait(); close(exited) }()
	defer func() {
		cmd.Process.Kill()
		<-exited
	}()

	got, err := waitForPull("http://"+addr+"/metrics", exited)
	select {
	case <-exited:
		err = fmt.Errorf("sunlight exited: %v", waitErr)
	default:
	}
	if err != nil {
		return 0, fmt.Errorf("%w\n%s", err, &stderr)
	}
	if got != fmt.Sprint(want) {
		return 0, fmt.Errorf("sunlight loaded %s logs, want %d\n%s", got, want, &stderr)
	}
	return want, nil
}

// waitForPull polls Sunlight's metrics until it has pulled the log list, and
// returns the value of the mirrored_logs metric.
func waitForPull(url string, exited <-chan struct{}) (string, error) {
	timeout := time.After(30 * time.Second)
	for {
		select {
		case <-exited:
			return "", nil // reported by the caller
		case <-timeout:
			return "", errors.New("timed out waiting for Sunlight to load the list")
		case <-time.After(100 * time.Millisecond):
		}
		metrics, err := fetch(url)
		if err != nil {
			continue
		}
		if strings.Contains(metrics, "\nsunlight_witness_log_list_pull_errors_total{list=\"list.txt\"} ") {
			return "", errors.New("sunlight failed to load the list")
		}
		if strings.Contains(metrics, "\nsunlight_witness_log_list_pull_timestamp_seconds{list=\"list.txt\"} ") {
			_, rest, _ := strings.Cut(metrics, "\nsunlight_witness_mirrored_logs ")
			got, _, _ := strings.Cut(rest, "\n")
			return got, nil
		}
	}
}

func fetch(url string) (string, error) {
	resp, err := http.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

// freeAddr returns a currently unused localhost address.
func freeAddr() (string, error) {
	l, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}
