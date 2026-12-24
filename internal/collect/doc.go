// Package collect is the agent's side of collecting. It calls the collector
// services at the same time and gathers their evidence. If a collector cannot
// answer, or its answer cannot be trusted, that is recorded as a gap.
//
// The collectors' side of the conversation is in internal/collector.
package collect
