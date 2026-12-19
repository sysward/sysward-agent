//go:build go1.24

// The module targets Go 1.17 for legacy systems. With that directive even
// modern Go builds otherwise inherit tlsmlkem=0.
//go:debug tlsmlkem=1

package main
