package linemanager

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// The spool contains diagnostics only. No replay path invokes routing,
// settlement, upstream requests or health sampling. It is a single-process
// durable fallback, not shared coordination across gateway replicas.
type traceSpool struct {
	mu             sync.Mutex
	directory      string
	maxFiles       int
	maxBytes       int64
	maxRecordBytes int64
	entries        map[string]traceSpoolEntry
	reserved       map[string]bool
	bytes          int64
	writeFailures  int64
	replayFailures int64
	lost           int64
	replayed       int64
	lastError      string
	unavailable    bool
	replaying      bool
}
type traceSpoolEntry struct {
	Size       int64
	CreatedAt  int64
	Generation uint64
}
type traceSpoolEnvelope struct {
	Version   int   `json:"version"`
	CreatedAt int64 `json:"created_at"`
	Trace     Trace `json:"trace"`
}
type TraceSpoolStatus struct {
	Enabled        bool   `json:"enabled"`
	Ready          bool   `json:"ready"`
	Pending        int    `json:"pending"`
	Bytes          int64  `json:"bytes"`
	Reserved       int    `json:"reserved"`
	ReservedBytes  int64  `json:"reserved_bytes"`
	MaxFiles       int    `json:"max_files"`
	MaxBytes       int64  `json:"max_bytes"`
	MaxRecordBytes int64  `json:"max_record_bytes"`
	OldestSeconds  int64  `json:"oldest_seconds"`
	WriteFailures  int64  `json:"write_failures"`
	ReplayFailures int64  `json:"replay_failures"`
	Lost           int64  `json:"lost"`
	Replayed       int64  `json:"replayed"`
	LastError      string `json:"last_error"`
	CounterScope   string `json:"counter_scope"`
	SingleInstance bool   `json:"single_instance"`
}

var traceSpools sync.Map // *Manager -> *traceSpool; each Manager owns one worker lifecycle.

func (m *Manager) InitTraceSpool() error {
	if _, exists := traceSpools.Load(m); exists {
		return nil
	}
	s := &traceSpool{directory: strings.TrimSpace(os.Getenv("LINE_DIAGNOSTIC_SPOOL_DIR")), maxFiles: 10000, maxBytes: 256 << 20, maxRecordBytes: 1 << 20, entries: map[string]traceSpoolEntry{}, reserved: map[string]bool{}}
	if s.directory == "" {
		traceSpools.Store(m, s)
		return nil
	}
	if !filepath.IsAbs(s.directory) {
		return errors.New("diagnostic spool directory must be absolute")
	}
	for _, item := range []struct {
		name   string
		target *int64
	}{{"LINE_DIAGNOSTIC_SPOOL_MAX_BYTES", &s.maxBytes}, {"LINE_DIAGNOSTIC_SPOOL_MAX_RECORD_BYTES", &s.maxRecordBytes}} {
		if value := os.Getenv(item.name); value != "" {
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 1024 {
				return errors.New("invalid diagnostic spool byte capacity")
			}
			*item.target = n
		}
	}
	if value := os.Getenv("LINE_DIAGNOSTIC_SPOOL_MAX_FILES"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 1000000 {
			return errors.New("invalid diagnostic spool file capacity")
		}
		s.maxFiles = n
	}
	if s.maxRecordBytes > s.maxBytes {
		return errors.New("diagnostic record capacity exceeds total spool capacity")
	}
	s.directory = filepath.Clean(s.directory)
	// When run from a source checkout, do not put request diagnostics in Git.
	if cwd, err := os.Getwd(); err == nil {
		for current := cwd; current != filepath.Dir(current); current = filepath.Dir(current) {
			if _, err = os.Stat(filepath.Join(current, ".git")); err == nil {
				rel, relErr := filepath.Rel(current, s.directory)
				if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
					return errors.New("diagnostic spool must be outside the source checkout")
				}
				break
			}
		}
	}
	if err := os.MkdirAll(s.directory, 0700); err != nil {
		return errors.New("cannot create diagnostic spool directory")
	}
	entries, err := os.ReadDir(s.directory)
	if err != nil {
		return errors.New("cannot read diagnostic spool directory")
	}
	for _, entry := range entries {
		pendingTemporary := strings.HasPrefix(entry.Name(), ".spool-pending-")
		if !validSpoolFilename(entry.Name()) && !pendingTemporary {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("diagnostic spool cannot contain symbolic record links")
		}
		info, err := entry.Info()
		if err != nil {
			return errors.New("cannot inspect diagnostic spool record")
		}
		if !info.Mode().IsRegular() {
			return errors.New("invalid diagnostic spool record type")
		}
		name := entry.Name()
		if pendingTemporary {
			// A process may stop after file.Sync but before atomic rename. A
			// complete envelope is recoverable; incomplete/conflicting staging
			// files remain counted and visible rather than discarded silently.
			var envelope traceSpoolEnvelope
			path := filepath.Join(s.directory, name)
			var data []byte
			if info.Size() <= s.maxRecordBytes {
				data, err = os.ReadFile(path)
			} else {
				err = errors.New("pending diagnostic exceeds record capacity")
			}
			if err == nil {
				err = common.Unmarshal(data, &envelope)
			}
			if err == nil && envelope.Version == 1 && envelope.Trace.ID != "" && envelope.Trace.Status != "running" {
				target := notificationHash(envelope.Trace.ID) + ".json"
				if _, statErr := os.Stat(filepath.Join(s.directory, target)); errors.Is(statErr, os.ErrNotExist) {
					if renameErr := os.Rename(path, filepath.Join(s.directory, target)); renameErr == nil {
						name = target
					}
				}
			}
			if name == entry.Name() {
				s.lastError = "incomplete or conflicting diagnostic staging file preserved; review required"
			}
		}
		s.entries[name] = traceSpoolEntry{Size: info.Size(), CreatedAt: info.ModTime().Unix()}
		s.bytes += info.Size()
	}
	// Validate actual ability to persist at startup, not just directory existence.
	probe, err := os.CreateTemp(s.directory, ".spool-probe-")
	if err != nil {
		return errors.New("diagnostic spool directory is not writable")
	}
	probeName := probe.Name()
	err = probe.Close()
	_ = os.Remove(probeName)
	if err != nil {
		return errors.New("diagnostic spool startup write failed")
	}
	traceSpools.Store(m, s)
	return nil
}

func validSpoolFilename(name string) bool {
	if len(name) != 69 || !strings.HasSuffix(name, ".json") {
		return false
	}
	for _, r := range name[:64] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}
func (m *Manager) traceSpool() (*traceSpool, error) {
	if err := m.InitTraceSpool(); err != nil {
		return nil, err
	}
	value, _ := traceSpools.Load(m)
	return value.(*traceSpool), nil
}

func (m *Manager) SpoolStatus() TraceSpoolStatus {
	s, err := m.traceSpool()
	if err != nil {
		return TraceSpoolStatus{Enabled: true, LastError: err.Error(), CounterScope: "since_process_start", SingleInstance: true}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	result := TraceSpoolStatus{Enabled: s.directory != "", Ready: s.directory != "" && !s.unavailable, Pending: len(s.entries), Bytes: s.bytes, Reserved: len(s.reserved), ReservedBytes: int64(len(s.reserved)) * s.maxRecordBytes, MaxFiles: s.maxFiles, MaxBytes: s.maxBytes, MaxRecordBytes: s.maxRecordBytes, WriteFailures: s.writeFailures, ReplayFailures: s.replayFailures, Lost: s.lost, Replayed: s.replayed, LastError: s.lastError, CounterScope: "since_process_start", SingleInstance: true}
	for _, entry := range s.entries {
		result.OldestSeconds = max(result.OldestSeconds, time.Now().Unix()-entry.CreatedAt)
	}
	return result
}

// Capacity is reserved before inference, under the same lock as enqueue. An
// in-flight request consumes one file and a full maximum-record byte allowance.
func (m *Manager) ReserveTraceSpool(requestID string) error {
	s, err := m.traceSpool()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directory == "" {
		return nil
	}
	if requestID == "" {
		return errors.New("diagnostic request ID is required")
	}
	if s.reserved[requestID] {
		return nil
	}
	if s.unavailable {
		return errors.New("diagnostic spool is unavailable")
	}
	if len(s.entries)+len(s.reserved) >= s.maxFiles || s.bytes+int64(len(s.reserved)+1)*s.maxRecordBytes > s.maxBytes {
		return errors.New("diagnostic spool capacity is reserved or full")
	}
	s.reserved[requestID] = true
	return nil
}
func (m *Manager) ReleaseTraceSpool(requestID string) {
	if value, ok := traceSpools.Load(m); ok {
		s := value.(*traceSpool)
		s.mu.Lock()
		delete(s.reserved, requestID)
		s.mu.Unlock()
	}
}
func (m *Manager) AdmitDiagnostics() error {
	status := m.SpoolStatus()
	if !status.Enabled {
		return nil
	}
	if !status.Ready || status.Pending+status.Reserved >= status.MaxFiles || status.Bytes+status.ReservedBytes+status.MaxRecordBytes > status.MaxBytes {
		return errors.New("diagnostic spool cannot admit another request")
	}
	return nil
}

func sanitizeSpoolTrace(trace Trace) Trace {
	trace.Error = safeIncidentText(trace.Error)
	trace.Payload = ""
	trace.Attempts = slices.Clone(trace.Attempts)
	for i := range trace.Attempts {
		trace.Attempts[i].Error = safeIncidentText(trace.Attempts[i].Error)
		trace.Attempts[i].QualityReason = safeIncidentText(trace.Attempts[i].QualityReason)
	}
	return trace
}

func (m *Manager) PersistFinalTrace(trace Trace) error {
	trace = sanitizeSpoolTrace(trace)
	defer m.ReleaseTraceSpool(trace.ID)
	if err := m.SaveTrace(trace); err == nil {
		return nil
	}
	s, err := m.traceSpool()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeFailures++
	if s.directory == "" {
		s.lost++
		s.lastError = "database write failed and persistent diagnostic spool is disabled"
		return errors.New(s.lastError)
	}
	data, err := common.Marshal(traceSpoolEnvelope{Version: 1, CreatedAt: time.Now().Unix(), Trace: trace})
	if err != nil {
		s.lost++
		s.lastError = "cannot encode final diagnostic record"
		return errors.New(s.lastError)
	}
	name := notificationHash(trace.ID) + ".json"
	old, exists := s.entries[name]
	reservedOthers := len(s.reserved)
	if s.reserved[trace.ID] {
		reservedOthers--
	}
	projectedFiles := len(s.entries) + reservedOthers
	if !exists {
		projectedFiles++
	}
	projectedBytes := s.bytes - old.Size + int64(len(data)) + int64(reservedOthers)*s.maxRecordBytes
	if trace.ID == "" || int64(len(data)) > s.maxRecordBytes || projectedFiles > s.maxFiles || projectedBytes > s.maxBytes {
		s.lost++
		s.lastError = "final diagnostic record exceeded reserved spool capacity"
		return errors.New(s.lastError)
	}
	temporary, err := os.CreateTemp(s.directory, ".spool-pending-")
	if err == nil {
		temporaryName := temporary.Name()
		defer os.Remove(temporaryName)
		if _, err = temporary.Write(data); err == nil {
			err = temporary.Sync()
		}
		closeErr := temporary.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(temporaryName, filepath.Join(s.directory, name))
		}
		if err == nil && runtime.GOOS != "windows" {
			var directory *os.File
			directory, err = os.Open(s.directory)
			if err == nil {
				err = directory.Sync()
				_ = directory.Close()
			}
		}
	}
	if err != nil {
		s.unavailable = true
		s.lost++
		s.lastError = "persistent diagnostic write failed; new enhanced requests are blocked"
		return errors.New(s.lastError)
	}
	s.entries[name] = traceSpoolEntry{Size: int64(len(data)), CreatedAt: time.Now().Unix(), Generation: old.Generation + 1}
	s.bytes = s.bytes - old.Size + int64(len(data))
	s.lastError = "database write failed; final diagnostic record durably queued"
	return nil
}

func (m *Manager) ReplayTraceSpool(limit int) error {
	s, err := m.traceSpool()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directory == "" || s.replaying {
		return nil
	}
	s.replaying = true
	defer func() { s.replaying = false }()
	names := make([]string, 0, len(s.entries))
	for name := range s.entries {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if s.entries[a].CreatedAt < s.entries[b].CreatedAt {
			return -1
		}
		if s.entries[a].CreatedAt > s.entries[b].CreatedAt {
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, name := range names[:min(len(names), max(1, min(limit, 100)))] {
		generation := s.entries[name].Generation
		path := filepath.Join(s.directory, name)
		file, readErr := os.Open(path)
		var data []byte
		if readErr == nil {
			data, readErr = io.ReadAll(io.LimitReader(file, s.maxRecordBytes+1))
			_ = file.Close()
		}
		var envelope traceSpoolEnvelope
		if readErr == nil {
			readErr = common.Unmarshal(data, &envelope)
		}
		if readErr == nil && (int64(len(data)) > s.maxRecordBytes || envelope.Version != 1 || envelope.Trace.ID == "" || notificationHash(envelope.Trace.ID)+".json" != name || envelope.Trace.Status == "running") {
			readErr = errors.New("invalid diagnostic spool envelope")
		}
		if readErr == nil {
			// Database recovery may be slow. Admission and other final records
			// must not wait on the replay transaction's network round trips.
			s.mu.Unlock()
			readErr = m.RestoreFinalTrace(sanitizeSpoolTrace(envelope.Trace))
			s.mu.Lock()
		}
		if readErr != nil {
			s.replayFailures++
			s.lastError = "diagnostic replay failed; pending file preserved"
			return fmt.Errorf("%s: %s", s.lastError, safeIncidentText(readErr.Error()))
		}
		if current, exists := s.entries[name]; !exists || current.Generation != generation {
			continue
		}
		if err = os.Remove(path); err != nil {
			s.replayFailures++
			s.lastError = "replayed diagnostic could not be removed; repeat is idempotent"
			return errors.New(s.lastError)
		}
		s.bytes -= s.entries[name].Size
		delete(s.entries, name)
		s.replayed++
	}
	// Retry a previously unwritable directory only through the bounded worker.
	if s.unavailable {
		probe, err := os.CreateTemp(s.directory, ".spool-probe-")
		if err != nil {
			return errors.New("diagnostic spool remains unwritable")
		}
		name := probe.Name()
		err = probe.Sync()
		_ = probe.Close()
		_ = os.Remove(name)
		if err != nil {
			return errors.New("diagnostic spool persistence probe failed")
		}
		s.unavailable = false
	}
	if len(s.entries) == 0 {
		s.lastError = ""
	}
	return nil
}
