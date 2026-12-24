// Package llm calls Claude through OpenRouter. The API key comes from an
// environment variable. In tests it can replay saved answers instead, so tests
// need no network and give the same result every time.
package llm
