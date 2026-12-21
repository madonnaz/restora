package main

import (
	"context"
	"fmt"
	"github.com/madonnaz/restora/internal/clustercli"
	"github.com/madonnaz/restora/internal/standalone"
	"github.com/madonnaz/restora/internal/version"
	"os"
	"os/signal"
	"strings"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	args := os.Args[1:]
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Println("restora backup|list|inspect|verify|restore|version [--policy NAME | --from s3://bucket/key | --to s3://bucket/prefix/]")
		return
	}
	if args[0] == "--version" || args[0] == "version" {
		fmt.Println(version.Version)
		return
	}
	for _, a := range args {
		if flag, _, _ := strings.Cut(a, "="); flag == "--policy" || flag == "--backup" {
			os.Exit(clustercli.Execute(ctx, args))
		}
	}
	os.Exit(standalone.Execute(ctx, args))
}
