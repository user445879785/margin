//go:build !linux

package main

import "fmt"

func runHWPlay([]string) int {
	fmt.Println("hwplay: only on the tablet")
	return 1
}
