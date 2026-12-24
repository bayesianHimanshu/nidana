// Package collector gives every collector service the same HTTP shape, so the
// agent can call them all in the same way. A collector only has to implement
// the small Collector interface.
//
// This is the collectors' side of the conversation. The agent's side, which
// calls them, is in internal/collect.
package collector

import (
	"context"
	"errors"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// Collector looks something up about one service. It must never change
// anything.
type Collector interface {
	// Name is the collector's short name, such as "changes".
	Name() string

	// Collect returns what it found for req. An empty result with a nil error
	// means "I looked and found nothing". If it could not look, or cannot
	// trust the answer, it must return an error.
	//
	// It returns ErrUnknownService if the service does not exist, and an
	// error that wraps context.DeadlineExceeded if its source was too slow.
	Collect(ctx context.Context, req Request) ([]incident.Evidence, error)
}

// Request says what to look up. NewHandler has already checked it: Service is
// not empty and Since is not after Until.
type Request struct {
	Service string // the service's name, such as "checkout"
	Since   time.Time
	Until   time.Time
}

// ErrUnknownService means the source was asked and has no such service.
var ErrUnknownService = errors.New("unknown service")
