package config

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
)

// manager.go implements the Configuration Center's snapshot manager
// (docs/configuration-center.md section 4.4). Readers get the current snapshot
// lock-free; an apply validates the whole candidate before swapping and then
// notifies subscribers in reload-class order (Hot, Rebuild, Restart).

// Source describes where a snapshot's values came from. It is informational:
// the UI shows it so an operator can tell a UI override from a default.
type Source struct {
	// Mode is the configuration mode: "development" or "production".
	Mode string
	// Origin is the highest layer that contributed: "default", "env" or
	// "postgres".
	Origin string
}

// Snapshot is an immutable configuration plus its version and provenance.
type Snapshot struct {
	Version uint64
	Source  Source
	// Values holds the typed effective value of every overridden key.
	Values map[string]any
	// Config is the resolved configuration consumers read.
	Config Config
}

// validate re-checks every override against its registry Spec. BuildSnapshot
// already does this; it is repeated on Apply as a last line of defence so a
// hand-built Snapshot cannot slip through unvalidated.
func (s Snapshot) validate() error {
	for key, value := range s.Values {
		spec, ok := Lookup(key)
		if !ok {
			return fmt.Errorf("snapshot references unknown key %s", key)
		}
		if spec.Validate != nil {
			if err := spec.Validate(value); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	return nil
}

// Subscriber is a reload-class-aware consumer. Rebuild subscribers must keep
// the previous resource serving when Reload fails (CFG-009).
type Subscriber interface {
	ReloadClass() ReloadClass
	Reload(ctx context.Context, next Config) error
}

// ReloadResult reports what an Apply did.
type ReloadResult struct {
	Applied  bool
	Version  uint64
	Hot      int
	Rebuild  int
	Restart  int
	Degraded bool
	Errors   []string
}

// Manager is the snapshot manager.
type Manager interface {
	// Current returns the active snapshot, or nil before the first Apply.
	Current() *Snapshot
	// Apply validates and swaps in next, then notifies subscribers.
	Apply(ctx context.Context, next Snapshot) (ReloadResult, error)
	// Subscribe registers a subscriber.
	Subscribe(Subscriber)
}

type manager struct {
	current     atomic.Pointer[Snapshot]
	mu          sync.Mutex
	subscribers []Subscriber
}

// NewManager returns an empty manager.
func NewManager() Manager {
	return &manager{}
}

func (m *manager) Current() *Snapshot { return m.current.Load() }

func (m *manager) Subscribe(s Subscriber) {
	if s == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subscribers = append(m.subscribers, s)
}

// Apply swaps in the new snapshot and notifies subscribers. A validation
// failure leaves the previous snapshot active (CFG-010). Applying an identical
// snapshot is a no-op (CFG-011). Subscriber errors are collected and reported,
// never rolled back (section 4.4).
func (m *manager) Apply(ctx context.Context, next Snapshot) (ReloadResult, error) {
	if err := next.validate(); err != nil {
		return ReloadResult{}, err
	}
	if prev := m.current.Load(); prev != nil && snapshotsEqual(prev, &next) {
		return ReloadResult{Applied: false, Version: next.Version}, nil
	}
	// Trap 4 in section 4.4 is explicitly chosen over a guessed default.
	m.current.Store(&next)

	m.mu.Lock()
	subs := append([]Subscriber(nil), m.subscribers...)
	m.mu.Unlock()
	sort.SliceStable(subs, func(i, j int) bool {
		return subs[i].ReloadClass() < subs[j].ReloadClass()
	})

	result := ReloadResult{Applied: true, Version: next.Version}
	for _, sub := range subs {
		err := sub.Reload(ctx, next.Config)
		class := sub.ReloadClass()
		switch class {
		case ReloadHot:
			result.Hot++
		case ReloadRebuild:
			result.Rebuild++
		case ReloadRestart:
			result.Restart++
		}
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", class, err))
			if class == ReloadRebuild || class == ReloadRestart {
				result.Degraded = true
			}
		}
	}
	return result, nil
}

// snapshotsEqual reports whether two snapshots carry the same effective values
// and resolved configuration. Version is deliberately ignored: a new revision
// with identical values is still a no-op on the live process.
func snapshotsEqual(a, b *Snapshot) bool {
	return reflect.DeepEqual(a.Values, b.Values) && reflect.DeepEqual(a.Config, b.Config)
}
