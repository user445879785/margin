//go:build !linux

package main

import (
	"errors"
	"fmt"
	"os/exec"
)

func runHWPlay([]string) int {
	fmt.Println("hwplay: only on the tablet")
	return 1
}

func hwHelperCommand(string) (*exec.Cmd, error) { return nil, errors.New("only on the tablet") }
