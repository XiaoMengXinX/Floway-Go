//go:build !darwin && !linux

package server

func currentThreadID() uint64 { return 0 }
