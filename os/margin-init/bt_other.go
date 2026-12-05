//go:build !linux

package main

import "fmt"

func runBT([]string) int {
	fmt.Println("bt: only on the tablet")
	return 1
}
