//go:build windows

package main

import (
	"fmt"
	"os"

	"quickdock/internal/platform"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		fmt.Printf("os.Executable: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("exe=%q\n", exe)

	if err := platform.RegisterContextMenu(exe); err != nil {
		fmt.Printf("RegisterContextMenu: %v\n", err)
		os.Exit(2)
	}
	fmt.Println("RegisterContextMenu: ok")

	if reg := platform.ContextMenuRegistered(exe); reg {
		fmt.Println("ContextMenuRegistered: true")
	} else {
		fmt.Println("ContextMenuRegistered: false")
	}
}