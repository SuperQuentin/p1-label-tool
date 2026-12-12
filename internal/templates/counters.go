package templates

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"p1labelstudio/internal/p1"
)

var counterMu sync.Mutex

// CountersPath is the file holding the last number used by each template.
func CountersPath() string { return filepath.Join(p1.DataDir, "counters.json") }

func readCounters() (map[string]int, error) {
	raw, err := os.ReadFile(CountersPath())
	if os.IsNotExist(err) {
		return map[string]int{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]int{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("counters.json is damaged (%v): fix or delete the file", err)
	}
	return m, nil
}

// NextCounter is the number the next label of the template gets. It changes nothing.
func NextCounter(name string) (int, error) {
	counterMu.Lock()
	defer counterMu.Unlock()
	m, err := readCounters()
	if err != nil {
		return 0, err
	}
	return m[name] + 1, nil
}

// CommitCounter records that the template has used numbers up to last (it never goes back).
func CommitCounter(name string, last int) error {
	counterMu.Lock()
	defer counterMu.Unlock()
	m, err := readCounters()
	if err != nil {
		return err
	}
	if last <= m[name] {
		return nil
	}
	m[name] = last
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p1.DataDir, 0o755); err != nil {
		return err
	}
	tmp := CountersPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, CountersPath())
}
