package management

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/securefile"
	"github.com/mythologyli/zju-connect/log"
)

type LogRecord struct {
	Source     string    `json:"source,omitempty"`
	Protocol   string    `json:"protocol,omitempty"`
	Process    string    `json:"process,omitempty"`
	SystemRule string    `json:"system_rule,omitempty"`
	Sequence   uint64    `json:"sequence"`
	At         time.Time `json:"at"`
	Connection string    `json:"connection,omitempty"`
	Group      string    `json:"group,omitempty"`
	Rule       string    `json:"rule,omitempty"`
	Target     string    `json:"target,omitempty"`
	Message    string    `json:"message"`
}

type journal struct {
	mu       sync.Mutex
	path     string
	file     *os.File
	size     int64
	day      string
	settings configs.LogRetention
	sequence uint64
	records  []LogRecord
}

func openJournal(dir string, settings configs.LogRetention) (*journal, error) {
	if err := securefile.MakeDir(dir); err != nil {
		return nil, err
	}
	j := &journal{path: filepath.Join(dir, "events.jsonl"), settings: settings}
	cutoff := time.Now().AddDate(0, 0, -settings.KeepDays)
	for i := 0; i <= 10; i++ {
		path := j.path
		if i > 0 {
			path = fmt.Sprintf("%s.%d", path, i)
		}
		if info, err := os.Stat(path); err == nil && (info.ModTime().Before(cutoff) || i > settings.Files) {
			_ = os.Remove(path)
		}
	}
	if err := j.open(); err != nil {
		return nil, err
	}
	// Retain the most recent bounded history across manager restarts.
	if _, err := j.file.Seek(0, io.SeekStart); err == nil {
		scanner := bufio.NewScanner(io.LimitReader(j.file, 64<<20))
		scanner.Buffer(make([]byte, 4096), 32<<10)
		for scanner.Scan() {
			var record LogRecord
			if json.Unmarshal(scanner.Bytes(), &record) == nil {
				j.sequence = max(j.sequence, record.Sequence)
				if !record.At.Before(cutoff) {
					j.remember(record)
				}
			}
		}
	}
	_, _ = j.file.Seek(0, io.SeekEnd)
	return j, nil
}

func (j *journal) open() error {
	file, err := securefile.OpenLock(j.path)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return err
	}
	j.file, j.size, j.day = file, info.Size(), info.ModTime().UTC().Format("2006-01-02")
	_, err = file.Seek(0, io.SeekEnd)
	return err
}

func (j *journal) remember(record LogRecord) {
	if len(j.records) >= 1000 {
		copy(j.records, j.records[1:])
		j.records = j.records[:999]
	}
	j.records = append(j.records, record)
}

func (j *journal) add(record LogRecord) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.sequence++
	record.Sequence, record.At = j.sequence, time.Now().UTC()
	record.Message = log.Redact(record.Message)
	record.SystemRule, record.Process = log.Redact(record.SystemRule), log.Redact(record.Process)
	record.Rule, record.Target = log.Redact(record.Rule), log.Redact(record.Target)
	j.remember(record)
	if j.file == nil {
		return
	}
	data, _ := json.Marshal(record)
	data = append(data, '\n')
	if j.size+int64(len(data)) > int64(j.settings.MaxSizeMB)<<20 || j.day != record.At.Format("2006-01-02") {
		_ = j.file.Close()
		j.file = nil
		_ = os.Remove(fmt.Sprintf("%s.%d", j.path, j.settings.Files))
		for i := j.settings.Files - 1; i >= 1; i-- {
			_ = os.Rename(fmt.Sprintf("%s.%d", j.path, i), fmt.Sprintf("%s.%d", j.path, i+1))
		}
		if err := os.Rename(j.path, j.path+".1"); err != nil && !os.IsNotExist(err) {
			return
		}
		if j.open() != nil {
			return
		}
		cutoff := record.At.AddDate(0, 0, -j.settings.KeepDays)
		for i := 1; i <= j.settings.Files; i++ {
			path := fmt.Sprintf("%s.%d", j.path, i)
			if info, err := os.Stat(path); err == nil && info.ModTime().Before(cutoff) {
				_ = os.Remove(path)
			}
		}
	}
	n, _ := j.file.Write(data)
	j.size += int64(n)
}

func (j *journal) list(after uint64, connection, group string) []LogRecord {
	j.mu.Lock()
	defer j.mu.Unlock()
	result := make([]LogRecord, 0)
	cutoff := time.Now().AddDate(0, 0, -j.settings.KeepDays)
	for _, record := range j.records {
		if record.Sequence <= after || record.At.Before(cutoff) || connection != "" && record.Connection != connection || group != "" && record.Group != group {
			continue
		}
		result = append(result, record)
	}
	if len(result) > 500 {
		result = result[len(result)-500:]
	}
	return result
}

func (j *journal) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file != nil {
		j.file.Close()
		j.file = nil
	}
}
