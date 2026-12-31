// Package score asks the model several times about saved runs and compares each
// checked answer with the true cause, so we can measure how often it is right.
//
// The true cause is only used to label a run before the calls and to judge the
// answers after them. It never gets near a prompt: the question comes from package
// ask, which cannot import package truth.
//
// Only cmd/score may import this package.
package score
