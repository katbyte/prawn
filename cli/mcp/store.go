package mcp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/katbyte/go-kt/clog"
	"github.com/katbyte/go-kt/cout"
	"github.com/katbyte/prawn/cli"
	"github.com/katbyte/prawn/cli/explore"
	lib "github.com/katbyte/prawn/lib/explore"
)

// how often the database is looked at for a change since the last build
const watchEvery = time.Minute

// store is what prawn mcp answers from: the explore page's data, built from the database, and built again when the database changes.
// The PRs come first and the close checks after, as the checks take a while and the PRs are most of what is asked.
type store struct {
	f      *cli.FlagData
	since  time.Time
	srcDir string // a provider checkout for the checks, "" for none

	mu      sync.RWMutex
	cur     *snapshot
	err     error         // why the last build failed, while there is nothing to answer from
	ready   chan struct{} // closed once there is something to answer from, or a build has failed
	stamp   time.Time     // when the database last changed, as the snapshot saw it
	running bool          // a build is under way
}

// snapshot is one build of the data, with the lookups the tools use.
type snapshot struct {
	data     *lib.Data
	byNumber map[int]*lib.PR
	same     *lib.Same
	checks   map[int][]string // a PR → the checks that list it
	checked  bool             // the close checks ran for it
	source   bool             // with a provider checkout, so every check could
	built    time.Time
}

func newStore(f *cli.FlagData, since time.Time) *store {
	s := &store{f: f, since: since, ready: make(chan struct{})}
	// the checks read a checkout only when it is there: cloning one takes minutes, and that is prawn explore's to do; without one the checks that
	// need none still run
	if dir := f.Cmd.SrcDir; dir != "" {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			s.srcDir = dir
		} else {
			clog.Log.Warnf("no provider checkout at %s: the deprecated check and resolved's landed class are left out", dir)
		}
	}
	return s
}

// get is the latest build, waiting for the first one.
func (s *store) get(ctx context.Context) (*snapshot, error) {
	select {
	case <-s.ready:
	case <-ctx.Done():
		return nil, errors.New("prawn is still reading its database: ask again in a moment")
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cur == nil {
		return nil, s.err
	}
	return s.cur, nil
}

// run builds the data and keeps it up to date until the context ends: the PRs, then the checks, then again whenever the database changes.
func (s *store) run(ctx context.Context) {
	s.build(false)
	s.build(true)

	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if changed := s.changed(); !changed.IsZero() {
				cout.Printf("<gray>the database changed at %s: reading it again</>\n", changed.Format(time.RFC3339))
				s.build(true)
			}
		}
	}
}

// changed is when the database last changed, if that is since the last build. Its writes land in the -wal file beside it first.
func (s *store) changed() time.Time {
	var latest time.Time
	for _, p := range []string{s.f.DBPath, s.f.DBPath + "-wal"} {
		if st, err := os.Stat(p); err == nil && st.ModTime().After(latest) {
			latest = st.ModTime()
		}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if !latest.After(s.stamp) || s.running {
		return time.Time{}
	}
	return latest
}

// build reads the database into a new snapshot and swaps it in. A failure keeps the last snapshot, so a database being replaced under
// the server costs a minute of staleness, not answers.
func (s *store) build(checks bool) {
	s.mu.Lock()
	s.running = true
	s.mu.Unlock()

	stamp := time.Now()
	snap, err := s.read(checks)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
	if err != nil {
		clog.Log.Errorf("reading the database: %v", err)
		if s.cur == nil {
			s.err = err
			s.signal()
		}
		return
	}

	s.cur, s.err, s.stamp = snap, nil, stamp
	s.signal()
}

func (s *store) signal() {
	select {
	case <-s.ready:
	default:
		close(s.ready)
	}
}

func (s *store) read(checks bool) (*snapshot, error) {
	d, err := s.f.OpenDB()
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()

	data, err := explore.Gather(s.f, d, s.since, time.Now().UTC(), s.srcDir, checks)
	if err != nil {
		return nil, err
	}

	return newSnapshot(data, checks, s.srcDir != ""), nil
}

// newSnapshot indexes a build of the data for the tools.
func newSnapshot(data *lib.Data, checked, source bool) *snapshot {
	snap := &snapshot{data: data, byNumber: map[int]*lib.PR{}, same: lib.NewSame(data.PRs), checks: map[int][]string{}, checked: checked, source: source, built: time.Now()}
	for i := range data.PRs {
		snap.byNumber[data.PRs[i].Number] = &data.PRs[i]
	}
	for _, c := range data.Checks {
		snap.checks[c.Number] = append(snap.checks[c.Number], c.Check)
	}
	return snap
}
