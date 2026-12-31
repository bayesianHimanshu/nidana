// Package check drops any claim in an answer that no stored evidence supports. A
// claim survives only if it cites evidence, and only evidence of this run.
//
// It cannot tell whether the evidence really supports the claim, or whether the
// reasoning is right.
package check
