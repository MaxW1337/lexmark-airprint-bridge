package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/MaxW1337/lexmark-airprint-bridge/internal/config"
	"github.com/MaxW1337/lexmark-airprint-bridge/internal/jobs"
)

// Store provides thread-safe, atomic JSON persistence under DATA_DIR (no CGO required).
type Store struct {
	mu         sync.RWMutex
	dir        string
	configPath string
	jobsPath   string
	cfg        config.Config
	jobs       []jobs.Job
	nextJobID  int
}

// Open initializes the data directory and loads existing configuration and job history.
func Open(base config.Config) (*Store, error) {
	if base.DataDir == "" {
		base.DataDir = "/data"
	}
	if err := os.MkdirAll(base.DataDir, 0o750); err != nil {
		return nil, fmt.Errorf("create data dir %q: %w", base.DataDir, err)
	}

	s := &Store{
		dir:        base.DataDir,
		configPath: filepath.Join(base.DataDir, "config.json"),
		jobsPath:   filepath.Join(base.DataDir, "jobs.json"),
		cfg:        base,
		jobs:       []jobs.Job{},
		nextJobID:  1,
	}

	if err := s.loadConfig(); err != nil {
		return nil, err
	}
	// Environment variables always override persisted config on startup.
	s.cfg.ApplyEnv()
	s.cfg.EnsureDefaults()

	if err := s.loadJobs(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) loadConfig() error {
	data, err := os.ReadFile(s.configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.cfg.EnsureDefaults()
			return s.saveConfigLocked()
		}
		return fmt.Errorf("read config %q: %w", s.configPath, err)
	}
	var loaded config.Config
	if err := json.Unmarshal(data, &loaded); err != nil {
		return fmt.Errorf("parse config %q: %w", s.configPath, err)
	}
	loaded.DataDir = s.dir
	loaded.EnsureDefaults()
	s.cfg = loaded
	return nil
}

func (s *Store) loadJobs() error {
	data, err := os.ReadFile(s.jobsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read jobs %q: %w", s.jobsPath, err)
	}
	var persisted struct {
		NextID int        `json:"next_id"`
		Jobs   []jobs.Job `json:"jobs"`
	}
	if err := json.Unmarshal(data, &persisted); err != nil {
		return fmt.Errorf("parse jobs %q: %w", s.jobsPath, err)
	}
	s.jobs = persisted.Jobs
	if s.jobs == nil {
		s.jobs = []jobs.Job{}
	}
	if persisted.NextID > 0 {
		s.nextJobID = persisted.NextID
	}
	for _, j := range s.jobs {
		if j.ID >= s.nextJobID {
			s.nextJobID = j.ID + 1
		}
	}
	return nil
}

func (s *Store) saveConfigLocked() error {
	return atomicWriteJSON(s.configPath, s.cfg)
}

func (s *Store) saveJobsLocked() error {
	payload := struct {
		NextID int        `json:"next_id"`
		Jobs   []jobs.Job `json:"jobs"`
	}{
		NextID: s.nextJobID,
		Jobs:   s.jobs,
	}
	return atomicWriteJSON(s.jobsPath, payload)
}

func atomicWriteJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o640); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// GetConfig returns a deep-enough copy of the current configuration.
func (s *Store) GetConfig() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := s.cfg
	out.Printers = append([]config.PrinterConfig(nil), s.cfg.Printers...)
	for i := range out.Printers {
		out.Printers[i].MediaSupported = append([]string(nil), s.cfg.Printers[i].MediaSupported...)
		out.Printers[i].Trays = append([]config.TrayConfig(nil), s.cfg.Printers[i].Trays...)
	}
	out.Discovery.FilterVendors = append([]string(nil), s.cfg.Discovery.FilterVendors...)
	return out
}

// UpdateConfig applies a mutation function atomically and persists config.json.
func (s *Store) UpdateConfig(fn func(cfg *config.Config) error) (config.Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cfg
	next.Printers = append([]config.PrinterConfig(nil), s.cfg.Printers...)
	if fn != nil {
		if err := fn(&next); err != nil {
			return s.cfg, err
		}
	}
	next.DataDir = s.dir
	next.EnsureDefaults()
	s.cfg = next
	if err := s.saveConfigLocked(); err != nil {
		return s.cfg, err
	}
	return s.cfg, nil
}

// GetPrinter returns a single printer configuration by ID.
func (s *Store) GetPrinter(id string) (config.PrinterConfig, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.cfg.Printers {
		if p.ID == id {
			return p, true
		}
	}
	return config.PrinterConfig{}, false
}

// UpsertPrinter inserts or updates a printer by ID or Host and persists the result.
func (s *Store) UpsertPrinter(p config.PrinterConfig) (config.PrinterConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.ID == "" {
		p.ID = config.Slugify(p.Name)
		if p.ID == "" {
			p.ID = config.Slugify(p.Host)
		}
	}
	idx := -1
	for i, existing := range s.cfg.Printers {
		if existing.ID == p.ID || (p.Host != "" && existing.Host == p.Host && existing.IPPPort == p.IPPPort) {
			idx = i
			break
		}
	}
	if idx >= 0 {
		existing := s.cfg.Printers[idx]
		if p.UUID == "" {
			p.UUID = existing.UUID
		}
		if existing.Manual && !p.Manual {
			// Preserve user-edited metadata when auto-discovery refreshes a manual printer.
			existing.LastSeen = p.LastSeen
			if existing.Model == "" {
				existing.Model = p.Model
			}
			s.cfg.Printers[idx] = existing
			s.cfg.EnsureDefaults()
			return s.cfg.Printers[idx], s.saveConfigLocked()
		}
		if p.Name == "" {
			p.Name = existing.Name
		}
		if p.Location == "" {
			p.Location = existing.Location
		}
		if len(p.Trays) == 0 {
			p.Trays = existing.Trays
		}
		if len(p.MediaSupported) == 0 {
			p.MediaSupported = existing.MediaSupported
		}
		s.cfg.Printers[idx] = p
	} else {
		s.cfg.Printers = append(s.cfg.Printers, p)
	}
	s.cfg.EnsureDefaults()
	var saved config.PrinterConfig
	for _, item := range s.cfg.Printers {
		if item.ID == p.ID || (p.Host != "" && item.Host == p.Host) {
			saved = item
			break
		}
	}
	return saved, s.saveConfigLocked()
}

// DeletePrinter removes a printer by ID.
func (s *Store) DeletePrinter(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, p := range s.cfg.Printers {
		if p.ID == id {
			s.cfg.Printers = append(s.cfg.Printers[:i], s.cfg.Printers[i+1:]...)
			return s.saveConfigLocked()
		}
	}
	return os.ErrNotExist
}

// AddJob creates a new job with a monotonically increasing ID and persists it.
func (s *Store) AddJob(j jobs.Job) jobs.Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.ID = s.nextJobID
	s.nextJobID++
	if j.CreatedAt.IsZero() {
		j.CreatedAt = time.Now().UTC()
	}
	j.Options.Normalize()
	if j.Status == "" {
		j.Status = jobs.StatusPending
	}
	s.jobs = append([]jobs.Job{j}, s.jobs...)
	if s.cfg.MaxJobHistory > 0 && len(s.jobs) > s.cfg.MaxJobHistory {
		s.jobs = s.jobs[:s.cfg.MaxJobHistory]
	}
	_ = s.saveJobsLocked()
	return j
}

// UpdateJob updates an existing job record by ID.
func (s *Store) UpdateJob(id int, fn func(j *jobs.Job)) (jobs.Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.jobs {
		if s.jobs[i].ID == id {
			fn(&s.jobs[i])
			_ = s.saveJobsLocked()
			return s.jobs[i], true
		}
	}
	return jobs.Job{}, false
}

// GetJob returns a job by ID.
func (s *Store) GetJob(id int) (jobs.Job, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, j := range s.jobs {
		if j.ID == id {
			return j, true
		}
	}
	return jobs.Job{}, false
}

// ListJobs returns recent jobs, optionally filtered by printerID and limit.
func (s *Store) ListJobs(printerID string, limit int) []jobs.Job {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]jobs.Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		if printerID != "" && j.PrinterID != printerID {
			continue
		}
		out = append(out, j)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].ID > out[j].ID
	})
	return out
}

// ClearJobs removes all stored job history entries.
func (s *Store) ClearJobs() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = []jobs.Job{}
	return s.saveJobsLocked()
}
