//go:build !unix

package main

// own does nothing where files have no owner to set.
func own(string, string, bool) error { return nil }
