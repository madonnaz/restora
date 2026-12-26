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
		fmt.Println("restora gate|history|doctor|backup|list|inspect|verify|restore [--plan]|report|version [--policy NAME | --from s3://bucket/key | --to s3://bucket/prefix/]")
		return
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		switch args[0] {
		case "gate":
			fmt.Println("restora gate --policy NAME[,NAME...] [-n NAMESPACE] [--output json]")
			return
		case "history":
			fmt.Println("restora history (--policy NAME [-n NAMESPACE] | --input DIRECTORY) [--since 30d] [--limit 20] [--format table|html|json]")
			return
		case "doctor":
			fmt.Println(`restora doctor --policy NAME [-n NAMESPACE]
restora doctor --from s3://bucket/key [--region REGION] [--runner-image IMAGE] [--deep]
  External dumps require --postgres-version 16|17|18 or a Percona --runner-image
  --format pg_dump_custom|pg_dump_plain|mysqldump|xbstream|xbcloud [--compression gzip]
  To preview selection use a prefix ending in / and --match GLOB
  [--min-age 15m] [--max-age 24h] [--require-checksum] [--checksum-suffix .sha256]
  --deep streams the entire archive. No database or Job is started.`)
			return
		case "restore":
			fmt.Println(`restora restore --plan --policy NAME [-n NAMESPACE]
restora restore --plan --from s3://bucket/prefix/ --latest-verified [--policy-uid UID] [--checks FILE]
restora restore --plan --from s3://bucket/path/manifest.json
  Preview only. Use --output json for structured output.
  To restore, remove --plan and supply --target-url-env NAME for S3
  or --latest-verified --target-url-secret NAME for Kubernetes.
  Standalone verify and restore support --progress on stderr.`)
			return
		}
	}
	if args[0] == "--version" || args[0] == "version" {
		fmt.Println(version.Version)
		return
	}
	if args[0] == "report" || args[0] == "history" || args[0] == "gate" {
		os.Exit(clustercli.Execute(ctx, args))
	}
	for _, a := range args {
		if flag, _, _ := strings.Cut(a, "="); flag == "--policy" || flag == "--backup" {
			os.Exit(clustercli.Execute(ctx, args))
		}
	}
	os.Exit(standalone.Execute(ctx, args))
}
