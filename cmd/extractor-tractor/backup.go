package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/term"

	"github.com/pcmerc/extractor-tractor/internal/backup"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

func cmdBackup(ctx context.Context, args []string) error {
	flags := newFlags("backup", "[options] FILE", "Save all accounts and songs of the web application in one file, also while it runs.\n"+
		"With \"-\" as FILE, the backup goes to standard output.\n\n"+
		"Whoever has the file has everything: songs, e-mail addresses, and the secrets for signing in.\n"+
		"Encrypt it before you put it on somebody else's computer. Your settings, such as .env, aren't in it.")
	dataDir := flags.String("data-dir", webDir(), "the web application's data `folder`")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		flags.Usage()
		return errUsage
	}
	privateFiles()
	write := func(to io.Writer) (backup.Info, error) {
		info, err := backup.Write(ctx, *dataDir, to, buildVersion())
		if errors.Is(err, backup.ErrNoSite) {
			err = fmt.Errorf("the web application keeps nothing in %s; choose another folder with -data-dir", *dataDir)
		}
		return info, err
	}
	var info backup.Info
	path := rest[0]
	if path == "-" {
		if term.IsTerminal(int(os.Stdout.Fd())) {
			return errors.New("a backup can't be shown on the screen; send it to a file, or give a name instead of \"-\"")
		}
		info, err = write(os.Stdout)
	} else {
		info, err = newFile(path, write)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Saved %s.\n", contents(info))
	if info.Left > 0 {
		fmt.Fprintf(os.Stderr, "Left out %s that changed meanwhile. The next backup has them, unless they were deleted.\n", plural(info.Left, "song"))
	}
	return nil
}

// newFile writes a file that is there only when it is complete, and never replaces one.
func newFile(path string, write func(io.Writer) (backup.Info, error)) (backup.Info, error) {
	if _, err := os.Lstat(path); err == nil {
		return backup.Info{}, fmt.Errorf("%s exists already", path)
	}
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*") // only for this user
	if err != nil {
		return backup.Info{}, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	info, err := write(file)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return info, err
	}
	return info, os.Rename(file.Name(), path)
}

func cmdRestore(ctx context.Context, args []string) error {
	flags := newFlags("restore", "[options] FILE", "Put back what \"backup\" saved. Stop the web application first.\n"+
		"With \"-\" as FILE, the backup is read from standard input.\n\n"+
		"Everything is then as it was when the backup was made: old passwords count again, and deleted songs\nand links are back. Everybody has to sign in again.")
	dataDir := flags.String("data-dir", webDir(), "the web application's data `folder`")
	replace := flags.Bool("replace", false, "take the place of the accounts and songs that are there; they are moved to another folder, not deleted")
	check := flags.Bool("check", false, "only see whether the backup is complete and undamaged")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		flags.Usage()
		return errUsage
	}
	privateFiles()
	from := os.Stdin
	if rest[0] != "-" {
		if from, err = os.Open(rest[0]); err != nil {
			return err
		}
		defer from.Close()
	} else if term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("there is no backup on standard input")
	}
	if *check {
		info, err := backup.Check(ctx, from)
		if err != nil {
			return err
		}
		fmt.Printf("The backup of %s is complete and undamaged: %s in %s.\n", when(info), size(info.Bytes), plural(info.Files, "file"))
		return nil
	}
	info, err := backup.Restore(ctx, from, *dataDir, *replace)
	switch {
	case errors.Is(err, backup.ErrExists):
		return fmt.Errorf("there are accounts and songs in %s already; with -replace, the backup takes their place and they are moved to another folder", *dataDir)
	case errors.Is(err, store.ErrInUse):
		return errors.New("the web application is running; stop it first")
	case err != nil:
		return err
	}
	fmt.Printf("Restored %s from the backup of %s.\n", contents(info), when(info))
	if info.Aside != "" {
		fmt.Printf("What was there before is in %s. Delete it when you don't need it any more.\n", info.Aside)
	}
	return nil
}

func contents(info backup.Info) string {
	return fmt.Sprintf("%s and %s (%s)", plural(info.Users, "account"), plural(info.Songs, "song"), size(info.Bytes))
}

func when(info backup.Info) string { return info.Created.Local().Format("2 January 2006 15:04") }

func plural(count int, thing string) string {
	if count == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", count, thing)
}

func size(bytes int64) string {
	if bytes < 1e9 {
		return fmt.Sprintf("%d MB", (bytes+1e6-1)/1e6)
	}
	return fmt.Sprintf("%.1f GB", float64(bytes)/1e9)
}
