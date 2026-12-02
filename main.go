package main

import (
	"context"
	"log"

	"charm.land/fang/v2"
	"github.com/kumojin/repo-backup-cli/cmd"
	"github.com/kumojin/repo-backup-cli/internal/version"
)

func main() {
	rootCmd, err := cmd.RootCommand()
	if err != nil {
		log.Fatalf("could not create root command: %v", err)
	}

	opts := []fang.Option{
		fang.WithVersion(version.Tag),
		fang.WithCommit(version.Commit),
	}

	if err := fang.Execute(context.Background(), rootCmd, opts...); err != nil {
		log.Fatal(err)
	}
}
