// Command extractor-tractor splits songs into separate instrument tracks, on
// the command line or as a web application.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"

	"github.com/pcmerc/extractor-tractor/internal/sandbox"
)

// Set by the release build.
var version = "dev"

const usage = `Extractor Tractor splits a song into separate instrument tracks.

Usage:
  extractor-tractor <command> [options]

On your own files:
  separate FILE...    split songs into tracks
  mix FOLDER          make a backing track from separated tracks
  update FOLDER...    add what newer versions find out to songs from older ones
  guitars FOLDER      split the guitar track into lead and rhythm, at an outside service

Web application:
  serve               run the web application
  user                add, list, block and delete accounts
  invite              create an invite code for a new account
  backup FILE         save all accounts and songs in one file
  restore FILE        put them back

Separation engine:
  setup               install the AI engine and download its models
  doctor              check that everything needed is in place
  engine              offer this machine's engine to others over the network

  version             print the version

Run "extractor-tractor <command> -h" for the options of a command.
`

// errUsage means that the user has already been told what was wrong.
var errUsage = errors.New("usage")

func main() {
	// Must come first: this process may be the sandbox around ffmpeg.
	sandbox.MaybeRunChild()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	commands := map[string]func(context.Context, []string) error{
		"separate": cmdSeparate, "mix": cmdMix, "update": cmdUpdate, "guitars": cmdGuitars, "serve": cmdServe, "engine": cmdEngine,
		"setup": cmdSetup, "doctor": cmdDoctor, "user": cmdUser, "invite": cmdInvite, "backup": cmdBackup, "restore": cmdRestore, "health": cmdHealth,
	}
	name := ""
	if len(os.Args) > 1 {
		name = os.Args[1]
	}
	switch name {
	case "", "help", "-h", "--help":
		fmt.Print(usage)
		return
	case "version", "--version":
		fmt.Printf("extractor-tractor %s %s/%s\n", buildVersion(), runtime.GOOS, runtime.GOARCH)
		return
	}
	run, ok := commands[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "Unknown command %q. Run \"extractor-tractor help\" for a list.\n", name)
		os.Exit(2)
	}
	switch err := run(ctx, os.Args[2:]); {
	case err == nil:
	case errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errUsage):
		os.Exit(2)
	case ctx.Err() != nil:
		fmt.Fprintln(os.Stderr, "Stopped.")
		os.Exit(130)
	default:
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func buildVersion() string {
	if version == "dev" {
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
			return info.Main.Version
		}
	}
	return version
}

// newFlags returns a flag set that explains itself.
func newFlags(name, arguments, about string) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "%s\n\nUsage:\n  extractor-tractor %s\n", about, strings.TrimSpace(name+" "+arguments))
		any := false
		flags.VisitAll(func(*flag.Flag) { any = true })
		if any {
			fmt.Fprintln(flags.Output(), "\nOptions:")
			flags.PrintDefaults()
		}
	}
	return flags
}

// parse allows options before, between and after the other arguments, which it
// returns. Everything after "--" is taken literally.
func parse(flags *flag.FlagSet, args []string) ([]string, error) {
	var rest, literal []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, literal = args[:i], args[i+1:]
	}
	for {
		if err := flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, errUsage // flag has printed the problem
		}
		if flags.NArg() == 0 {
			return append(rest, literal...), nil
		}
		rest = append(rest, flags.Arg(0))
		args = flags.Args()[1:]
	}
}

// noArguments is parse for commands that take options only.
func noArguments(flags *flag.FlagSet, args []string) error {
	rest, err := parse(flags, args)
	if err == nil && len(rest) > 0 {
		fmt.Fprintf(os.Stderr, "Unexpected argument %q.\n", rest[0])
		return errUsage
	}
	return err
}

// defaultDir is where the engine and the web application keep their files.
func defaultDir() string {
	if dir := os.Getenv("EXTRACTOR_HOME"); dir != "" {
		return dir
	}
	if dir := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "extractor-tractor")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "extractor-tractor-data"
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "extractor-tractor")
	case "windows":
		if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
			return filepath.Join(dir, "extractor-tractor")
		}
	}
	return filepath.Join(home, ".local", "share", "extractor-tractor")
}

// readSecret reads a secret from a file. Secrets are not accepted as options,
// because other users of the machine can see a program's options.
func readSecret(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 4<<10))
	if err != nil {
		return "", err
	}
	secret := strings.TrimSpace(string(data))
	if secret == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	if info, err := file.Stat(); err == nil && runtime.GOOS != "windows" && info.Mode().Perm()&0o004 != 0 {
		slog.Warn("secret file can be read by every user of this machine", "file", path)
	}
	return secret, nil
}
