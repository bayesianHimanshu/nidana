// Package truth records the true cause of each planted incident, for scoring
// the agent's answer later.
//
// The records are in a folder outside the repository and outside runs/, which
// only its owner can open. That does not hide them from a program that runs as
// the same user, so the agent must never get access to files there.
//
// Only cmd/injector, cmd/score and the inject and score packages may import
// this package. The agent must never see the answer.
package truth
