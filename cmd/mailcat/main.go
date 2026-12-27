// Package main implements the mailcat CLI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/hanleo-6/mailcat/internal/config"
	"github.com/hanleo-6/mailcat/internal/convert"
	"github.com/hanleo-6/mailcat/internal/notify"
	"github.com/hanleo-6/mailcat/internal/server"
	"github.com/hanleo-6/mailcat/internal/store"
)

const (
	exitOK      = 0
	exitRuntime = 1
	exitUsage   = 2
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		printUsage(os.Stderr)
		return exitUsage
	}

	switch args[0] {
	case "init":
		return runInit(args[1:])
	case "serve":
		return runServe(args[1:])
	case "send":
		return runSend(args[1:])
	case "ls":
		return runLs(args[1:])
	case "rm":
		return runRm(args[1:])
	case "token":
		return runToken(args[1:])
	case "version", "-v", "--version":
		fmt.Println(resolveVersion())
		return exitOK
	case "-h", "--help", "help":
		printUsage(os.Stdout)
		return exitOK
	default:
		fmt.Fprintf(os.Stderr, "mailcat: unknown command %q\n\n", args[0])
		printUsage(os.Stderr)
		return exitUsage
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: mailcat <command> [flags]")
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  init [--force]           Create config (0600) with a fresh token and directories")
	_, _ = fmt.Fprintln(w, "  serve                    Run the HTTP server in the foreground")
	_, _ = fmt.Fprintln(w, "  send [--once] <file>...  Add files to the outbox")
	_, _ = fmt.Fprintln(w, "  ls [--all]               List outbox items")
	_, _ = fmt.Fprintln(w, "  rm <id>... | --all       Remove outbox items")
	_, _ = fmt.Fprintln(w, "  token                    Print the bearer token from the config")
	_, _ = fmt.Fprintln(w, "  version                  Print the mailcat version")
}

func resolveVersion() string {
	if version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return version
}

func runInit(args []string) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	force := fs.Bool("force", false, "overwrite an existing config file")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "mailcat init: unexpected arguments")
		return exitUsage
	}

	cfgPath, err := config.Path()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat init: %v\n", err)
		return exitRuntime
	}

	cfg, err := config.Default()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat init: %v\n", err)
		return exitRuntime
	}

	tok, err := config.GenerateToken()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat init: %v\n", err)
		return exitRuntime
	}
	cfg.Token = tok

	if err := config.Write(cfgPath, cfg, *force); err != nil {
		if errors.Is(err, os.ErrExist) {
			fmt.Fprintf(os.Stderr, "mailcat init: config already exists at %s (use --force to overwrite)\n", cfgPath)
			return exitRuntime
		}
		fmt.Fprintf(os.Stderr, "mailcat init: %v\n", err)
		return exitRuntime
	}

	if err := os.MkdirAll(cfg.InboxDir, 0o750); err != nil {
		fmt.Fprintf(os.Stderr, "mailcat init: create inbox_dir: %v\n", err)
		return exitRuntime
	}
	if err := os.MkdirAll(cfg.OutboxDir, 0o750); err != nil {
		fmt.Fprintf(os.Stderr, "mailcat init: create outbox_dir: %v\n", err)
		return exitRuntime
	}

	fmt.Fprintf(os.Stderr, "wrote %s\n", cfgPath)
	fmt.Println(cfg.Token)
	return exitOK
}

func runToken(args []string) int {
	fs := flag.NewFlagSet("token", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "mailcat token: unexpected arguments")
		return exitUsage
	}

	cfgPath, err := config.Path()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat token: %v\n", err)
		return exitRuntime
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat token: %v\n", err)
		return exitRuntime
	}
	fmt.Println(cfg.Token)
	return exitOK
}

func runServe(args []string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "mailcat serve: unexpected arguments")
		return exitUsage
	}

	cfgPath, err := config.Path()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat serve: %v\n", err)
		return exitRuntime
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat serve: %v\n", err)
		return exitRuntime
	}

	logger := log.New(os.Stderr, "mailcat: ", log.LstdFlags)
	notifier := notify.New(logger)
	defer func() { _ = notifier.Close() }()

	pool := convert.New(cfg, notifier, logger)
	if pool != nil {
		defer pool.Close()
	}

	srv := server.New(cfg, logger)
	srv.SetNotifier(notifier)
	if pool != nil {
		srv.SetConverter(pool)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := srv.Run(ctx); err != nil {
		logger.Printf("error: %v", err)
		return exitRuntime
	}

	return exitOK
}

func runSend(args []string) int {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	once := fs.Bool("once", false, "delete item from outbox after pull")
	if fs.Parse(args) != nil || fs.NArg() == 0 {
		printUsage(os.Stderr)
		return exitUsage
	}
	cfgPath, err := config.Path()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat send: %v\n", err)
		return exitRuntime
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat send: %v\n", err)
		return exitRuntime
	}
	for _, path := range fs.Args() {
		item, err := store.OutboxAdd(cfg.OutboxDir, path, *once)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mailcat send: %v\n", err)
			return exitRuntime
		}
		fmt.Printf("%s  %s\n", item.ID, item.Name)
	}
	return exitOK
}

func runLs(args []string) int {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	all := fs.Bool("all", false, "include pulled items")

	if fs.Parse(args) != nil || fs.NArg() != 0 {
		printUsage(os.Stderr)
		return exitUsage
	}
	cfgPath, err := config.Path()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat ls: %v\n", err)
		return exitRuntime
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat ls: %v\n", err)
		return exitRuntime
	}
	items, err := store.OutboxList(cfg.OutboxDir, *all, cfg.OutboxTTL.Duration)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat ls: %v\n", err)
		return exitRuntime
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tSIZE\tAGE\tSTATE")
	for _, item := range items {
		state := "pending"
		if item.AckedAt != nil {
			state = "pulled"
		} else if item.Once {
			state = "once"
		}
		age := time.Since(item.CreatedAt).Round(time.Second)
		if age < 0 {
			age = 0
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", item.ID, item.Name, formatSize(item.Size), age, state)
	}
	if err := tw.Flush(); err != nil {
		fmt.Fprintf(os.Stderr, "mailcat ls: %v\n", err)
		return exitRuntime
	}
	return exitOK
}

func runRm(args []string) int {
	fs := flag.NewFlagSet("rm", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	all := fs.Bool("all", false, "remove all outbox items")

	if fs.Parse(args) != nil || (*all && fs.NArg() > 0) || (!*all && fs.NArg() == 0) {
		printUsage(os.Stderr)
		return exitUsage
	}
	cfgPath, err := config.Path()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat rm: %v\n", err)
		return exitRuntime
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mailcat rm: %v\n", err)
		return exitRuntime
	}
	if *all {
		removed, err := store.OutboxRemoveAll(cfg.OutboxDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mailcat rm: %v\n", err)
			return exitRuntime
		}
		fmt.Fprintf(os.Stderr, "removed %d item(s)\n", removed)
		return exitOK
	}
	for _, id := range fs.Args() {
		if err := store.OutboxRemove(cfg.OutboxDir, id); err != nil {
			fmt.Fprintf(os.Stderr, "mailcat rm: %s: %v\n", id, err)
			return exitRuntime
		}
	}
	return exitOK
}

func formatSize(n int64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case n >= gib:
		return fmt.Sprintf("%.1f GiB", float64(n)/gib)
	case n >= mib:
		return fmt.Sprintf("%.1f MiB", float64(n)/mib)
	case n >= kib:
		return fmt.Sprintf("%.1f KiB", float64(n)/kib)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
