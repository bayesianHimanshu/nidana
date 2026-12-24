// Package agent runs the investigation loop. It asks the model what to look
// at next, fetches that evidence through the collectors, and stops when it has
// an answer or reaches a limit on steps, time or cost. It never changes the
// cluster or the shop.
package agent
