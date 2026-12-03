//go:build !linux

package main

import "fmt"

func runBridge([]string) int {
	fmt.Println("margin-bridge runs only on the tablet")
	return 1
}
func bridgeKeeper() {}
