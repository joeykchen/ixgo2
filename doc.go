// Package ixgo2 documents the entry points for compiling and running scripts.
//
// Use github.com/joeykchen/ixgo2/compiler to compile Go sources, or
// github.com/joeykchen/ixgo2/xgo for XGo projects. Both produce a
// [github.com/joeykchen/ixgo2/runtime.Program] ready to run. Import github.com/joeykchen/ixgo2/runtime
// alone to load precompiled bytecode without linking the compiler.
//
//go:generate go run ./internal/cmd/imagegen
package ixgo2
