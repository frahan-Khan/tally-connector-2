// Package journal remembers every import request the agent has posted to TallyPrime, on disk, so that a request id
// is never posted twice (even after a restart) and the cloud can recover an answer that was lost on the way back.
package journal

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	Posting = "posting" // written (and flushed) before the request goes to TallyPrime
	Done    = "done"    // TallyPrime answered; Body is its answer
	NotSent = "not-sent" // failed before anything reached TallyPrime
	keep    = 45 * 24 * time.Hour
	maxKeep = 50000
)

type Entry struct {
	ID    string    `json:"id"`
	State string    `json:"state"`
	Port  int       `json:"port,omitempty"`
	GUID  string    `json:"guid,omitempty"`
	Body  string    `json:"body,omitempty"`
	At    time.Time `json:"at"`
}

type Journal struct {
	mu      sync.Mutex
	path    string
	f       *os.File
	entries map[string]Entry
	order   []string
	Since   time.Time // when this journal started; ids older than this are unknown to it
}

func Open(dir string) (*Journal, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	j := &Journal{path: filepath.Join(dir, "journal.jsonl"), entries: map[string]Entry{}}
	since := filepath.Join(dir, "journal.since")
	if b, err := os.ReadFile(since); err == nil {
		j.Since, _ = time.Parse(time.RFC3339Nano, string(b))
	}
	if j.Since.IsZero() {
		j.Since = time.Now().UTC()
		if err := os.WriteFile(since, []byte(j.Since.Format(time.RFC3339Nano)), 0o600); err != nil {
			return nil, err
		}
	}
	if f, err := os.Open(j.path); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var e Entry
			if json.Unmarshal(sc.Bytes(), &e) == nil && e.ID != "" {
				if _, seen := j.entries[e.ID]; !seen {
					j.order = append(j.order, e.ID)
				}
				j.entries[e.ID] = e
			}
		}
		f.Close()
	}
	if err := j.compact(); err != nil {
		return nil, err
	}
	return j, nil
}

// compact drops old entries and rewrites the file (atomically), then reopens it for appending.
func (j *Journal) compact() error {
	cut := time.Now().Add(-keep)
	var kept []string
	for _, id := range j.order {
		if e := j.entries[id]; e.At.After(cut) {
			kept = append(kept, id)
		} else {
			delete(j.entries, id)
		}
	}
	if len(kept) > maxKeep {
		for _, id := range kept[:len(kept)-maxKeep] {
			delete(j.entries, id)
		}
		kept = kept[len(kept)-maxKeep:]
	}
	j.order = kept
	tmp := j.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, id := range kept {
		b, _ := json.Marshal(j.entries[id])
		w.Write(append(b, '\n'))
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	f.Sync()
	f.Close()
	if err := os.Rename(tmp, j.path); err != nil {
		return err
	}
	if j.f != nil {
		j.f.Close()
	}
	j.f, err = os.OpenFile(j.path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	return err
}

func (j *Journal) Get(id string) (Entry, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	e, ok := j.entries[id]
	return e, ok
}

// Begin records that id is about to be posted. It returns the existing entry and false when id was seen before:
// the caller must then not post again.
func (j *Journal) Begin(id string, port int, guid string) (Entry, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if e, ok := j.entries[id]; ok {
		return e, false, nil
	}
	e := Entry{ID: id, State: Posting, Port: port, GUID: guid, At: time.Now().UTC()}
	if err := j.write(e); err != nil {
		return Entry{}, false, err
	}
	return e, true, nil
}

func (j *Journal) Finish(id, body string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	e := j.entries[id]
	e.ID, e.State, e.Body, e.At = id, Done, body, time.Now().UTC()
	return j.write(e)
}

// Abort records that id never reached TallyPrime (connection refused before sending).
func (j *Journal) Abort(id string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	e := j.entries[id]
	e.ID, e.State, e.At = id, NotSent, time.Now().UTC()
	return j.write(e)
}

func (j *Journal) write(e Entry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := j.f.Write(append(b, '\n')); err != nil {
		return err
	}
	if err := j.f.Sync(); err != nil {
		return err
	}
	if _, seen := j.entries[e.ID]; !seen {
		j.order = append(j.order, e.ID)
	}
	j.entries[e.ID] = e
	return nil
}

func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		return nil
	}
	return j.f.Close()
}
