//go:build !linux

package main

import (
	"context"
	"errors"
)

var errYtzygUnreachable = errors.New("warm yt-dlp unreachable")

func ytzygWarm() {}

func ytzygRun(context.Context, []string) ([]byte, string, int, error) {
	return nil, "", 0, errYtzygUnreachable
}

func runYtInfo([]string) int { return 2 }
