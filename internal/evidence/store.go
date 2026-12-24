package evidence

import (
	"fmt"
	"slices"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// Store holds the evidence of one run. The zero value is an empty store,
// ready to use. It is not safe for use by several goroutines at once: add the
// evidence after all the collectors have finished.
type Store struct {
	items []incident.Evidence // items[0] is E1, items[1] is E2, and so on
	index map[string]int      // from ID to position in items
}

// Add stores e under the next free ID and returns that ID. The first is E1.
// Any ID that e already has is replaced: only the store gives out IDs.
func (s *Store) Add(e incident.Evidence) string {
	if s.index == nil {
		s.index = map[string]int{}
	}
	e.ID = fmt.Sprintf("E%d", len(s.items)+1)
	s.index[e.ID] = len(s.items)
	s.items = append(s.items, e)
	return e.ID
}

// Get returns the evidence with the given ID. ok is false if there is none.
func (s *Store) Get(id string) (e incident.Evidence, ok bool) {
	i, ok := s.index[id]
	if !ok {
		return incident.Evidence{}, false
	}
	return s.items[i], true
}

// All returns every piece of evidence, in the order it was added. The slice
// is a copy, so the caller can sort it without disturbing the store.
func (s *Store) All() []incident.Evidence {
	return slices.Clone(s.items)
}
