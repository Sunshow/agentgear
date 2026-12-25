package audio

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

var taskBucket = []byte("seedaudio_billing_tasks")

// BillingTask is one completed SeedAudio generation that must be settled in
// sub2api, and the data sub2api's Seedance status poll needs to do it.
//
// ID is the deterministic task id returned by the stub create endpoint.
// sub2api's Seedance flow treats it as the task id and derives both the
// ownership/billing keys and the durable usage request id from it.
type BillingTask struct {
	ID            string `json:"id"`
	UpstreamID    string `json:"upstream_id"`
	Model         string `json:"model"`
	UpstreamModel string `json:"upstream_model"`
	Tier          string `json:"tier"`
	BillingModel  string `json:"billing_model"`
	DurationMs    int64  `json:"duration_ms"`
	// BilledDurationMs is DurationMs rounded up to a whole second. The channel
	// bills any partial second as a full second, so this is what sub2api bills.
	BilledDurationMs int64 `json:"billed_duration_ms,omitempty"`
	// BilledTokens is the direct completion_tokens value for tasks billed by
	// characters instead of duration (SeedTTS). It takes precedence over
	// BilledDurationMs and DurationMs.
	BilledTokens int64 `json:"billed_tokens,omitempty"`
	// GatewayPrefix identifies the adapter instance that owns this task when
	// multiple audio-family adapters share one store.
	GatewayPrefix    string `json:"gateway_prefix,omitempty"`
	CredentialSource string `json:"credential_source"`
	// CredentialHash fingerprints the caller's sub2api key for request-sourced
	// AUC tasks. Query requests must present the same key. The plaintext key
	// is never persisted.
	CredentialHash string `json:"credential_hash,omitempty"`
	Status         string `json:"status"`
	Attempts       int    `json:"attempts"`
	LastError      string `json:"last_error,omitempty"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
	SettledAt      int64  `json:"settled_at,omitempty"`
}

// billableDurationMs converts the Ark usage.duration_ms to the channel's
// per-second billing basis: partial seconds round up to a full second.
func billableDurationMs(durationMs int64) int64 {
	if durationMs <= 0 {
		return 0
	}
	return ((durationMs + 999) / 1000) * 1000
}

// billingTokens is the completion_tokens value returned by the stub. Older
// persisted tasks without BilledDurationMs still use the rounded-up duration.
func (t *BillingTask) billingTokens() int64 {
	if t == nil {
		return 0
	}
	if t.BilledTokens > 0 {
		return t.BilledTokens
	}
	if t.BilledDurationMs > 0 {
		return t.BilledDurationMs
	}
	return billableDurationMs(t.DurationMs)
}

func taskOwnedBy(task *BillingTask, prefix string) bool {
	if task == nil {
		return false
	}
	return task.GatewayPrefix == "" || task.GatewayPrefix == prefix
}

// Store is the bbolt-backed billing task store. The gateway shares one store
// between all seedaudio adapters.
type Store struct {
	db        *bolt.DB
	ttl       time.Duration
	mu        sync.Mutex
	lastSweep time.Time
}

func OpenStore(path string, ttl time.Duration) (*Store, error) {
	if path == "" {
		return nil, fmt.Errorf("audio store path is empty")
	}
	if directory := filepath.Dir(path); directory != "" && directory != "." {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return nil, fmt.Errorf("create audio store directory: %w", err)
		}
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open audio store: %w", err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(taskBucket)
		return err
	}); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init audio store: %w", err)
	}
	if ttl <= 0 {
		ttl = 72 * time.Hour
	}
	return &Store{db: db, ttl: ttl}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Put(task *BillingTask) error {
	if task == nil || task.ID == "" {
		return fmt.Errorf("billing task id is required")
	}
	payload, err := json.Marshal(task)
	if err != nil {
		return err
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(taskBucket).Put([]byte(task.ID), payload)
	}); err != nil {
		return err
	}
	s.sweep()
	return nil
}

func (s *Store) Get(id string) (*BillingTask, bool, error) {
	if id == "" {
		return nil, false, nil
	}
	var payload []byte
	err := s.db.View(func(tx *bolt.Tx) error {
		value := tx.Bucket(taskBucket).Get([]byte(id))
		if value == nil {
			return nil
		}
		payload = append(payload, value...)
		return nil
	})
	if err != nil || payload == nil {
		return nil, false, err
	}
	var task BillingTask
	if err := json.Unmarshal(payload, &task); err != nil {
		return nil, false, err
	}
	return &task, true, nil
}

func (s *Store) Update(id string, mutate func(*BillingTask)) (*BillingTask, error) {
	var updated BillingTask
	found := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(taskBucket)
		value := bucket.Get([]byte(id))
		if value == nil {
			return nil
		}
		found = true
		if err := json.Unmarshal(value, &updated); err != nil {
			return err
		}
		mutate(&updated)
		updated.UpdatedAt = time.Now().Unix()
		payload, err := json.Marshal(&updated)
		if err != nil {
			return err
		}
		return bucket.Put([]byte(id), payload)
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("audio task %s not found", id)
	}
	return &updated, nil
}

// ListPending returns every billing task that has not been settled yet.
func (s *Store) ListPending() ([]*BillingTask, error) {
	var tasks []*BillingTask
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(taskBucket).ForEach(func(_, value []byte) error {
			var task BillingTask
			if err := json.Unmarshal(value, &task); err != nil {
				return nil
			}
			if task.Status == BillingStatusPending {
				copied := task
				tasks = append(tasks, &copied)
			}
			return nil
		})
	})
	return tasks, err
}

// sweep removes records older than the TTL. It runs at most once an hour.
func (s *Store) sweep() {
	s.mu.Lock()
	if time.Since(s.lastSweep) < time.Hour {
		s.mu.Unlock()
		return
	}
	s.lastSweep = time.Now()
	s.mu.Unlock()

	cutoff := time.Now().Add(-s.ttl).Unix()
	_ = s.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(taskBucket)
		cursor := bucket.Cursor()
		for key, value := cursor.First(); key != nil; key, value = cursor.Next() {
			var task BillingTask
			if json.Unmarshal(value, &task) != nil {
				continue
			}
			created := task.CreatedAt
			if created == 0 {
				created = task.UpdatedAt
			}
			if created > 0 && created < cutoff {
				if err := cursor.Delete(); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
