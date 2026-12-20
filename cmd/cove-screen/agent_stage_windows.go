package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func runStageAgent(args []string) int {
	if len(args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: cove-screen --stage-agent directory version sha256")
		return 2
	}
	root, err := os.OpenRoot(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "open agent directory:", err)
		return 1
	}
	defer root.Close()
	endpoint, err := readPushURL(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read agent endpoint:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	path, err := stageAgent(ctx, &http.Client{Timeout: time.Minute}, root, endpoint, args[1], args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	staged := filepath.Join(args[0], filepath.FromSlash(path))
	if err := hardenStagedAgent(staged); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(staged)
	return 0
}
