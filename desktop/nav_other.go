//go:build !darwin

package main

import "context"

func installMouseNavMonitor(context.Context) {}

func removeMouseNavMonitor() {}
