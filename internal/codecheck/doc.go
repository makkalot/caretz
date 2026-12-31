// Package codecheck holds rules about caretz's own source code. They parse the
// code and never run it, so the same code always gives the same result, and
// they run with "go test ./...".
//
// Use a rule here for a mistake that compiles, passes ordinary tests, and is
// easy to repeat in new code, such as a tool that opens a path without the
// safe helpers. To add one, create <rule>_test.go with:
//
//   - a function from *repo to findings, which say what to use instead;
//   - a test that runs it on loadRepo and passes the findings to report;
//   - a test that runs it on parseRepo with small good and bad sources, so a
//     rule that stops finding anything fails too.
//
// Exceptions are listed next to the rule, by function, each with a reason. An
// exception that is no longer needed fails the rule.
package codecheck
