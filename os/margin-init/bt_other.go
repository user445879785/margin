//go:build !linux

package main

import (
	"errors"
	"fmt"
)

func runBT([]string) int {
	fmt.Println("bt: only on the tablet")
	return 1
}

type btProc struct{ lines chan string }

func btStart() (*btProc, error) { return nil, errors.New("only on the tablet") }
func (p *btProc) send(string)   {}
func (p *btProc) stop()         {}
