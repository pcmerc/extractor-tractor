package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/store"
	"github.com/pcmerc/extractor-tractor/internal/web"
)

func cmdUser(ctx context.Context, args []string) error {
	flags := newFlags("user", "add|list|password|one-step|admin|not-admin|disable|enable|delete [options] [NAME]", "Manage the web application's accounts. Passwords are asked for, or read from standard input.\n"+
		"\"one-step\" is for somebody who lost their phone and their recovery codes: it removes their authenticator app and passkeys,\nso that the password alone is enough. Make sure that it is really them who asks.\n"+
		"\"admin\" lets somebody look after accounts, invites and reported songs on the website.")
	dataDir := flags.String("data-dir", webDir(), "the web application's data `folder`")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 || len(rest) > 2 || (rest[0] == "list") != (len(rest) == 1) {
		flags.Usage()
		return errUsage
	}
	action, name := rest[0], ""
	if len(rest) == 2 {
		name = rest[1]
	}
	privateFiles()
	db, err := store.Open(ctx, *dataDir)
	if err != nil {
		return err
	}
	defer db.Close()

	switch action {
	case "list":
		return listUsers(ctx, db)
	case "add":
		if !web.ValidUsername(name) {
			return errors.New("a user name has 3 to 32 letters, digits, dashes or underscores, and starts with a letter or digit")
		}
		if _, err := db.UserByName(ctx, name); err == nil {
			return fmt.Errorf("%s exists already", name)
		}
		hash, err := askPassword(ctx, name)
		if err != nil {
			return err
		}
		if _, err := db.CreateUser(ctx, name, hash, ""); err != nil {
			return err
		}
		fmt.Printf("Added %s.\n", name)
		return nil
	}

	user, err := db.UserByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("there is no account called %s", name)
	}
	if err != nil {
		return err
	}
	switch action {
	case "password":
		hash, err := askPassword(ctx, name)
		if err != nil {
			return err
		}
		if err := db.SetPassword(ctx, user.ID, hash, ""); err != nil {
			return err
		}
		fmt.Printf("Changed the password of %s and signed them out everywhere.\n", user.Username)
	case "one-step":
		if err := db.RemoveSecondStep(ctx, user.ID); err != nil {
			return err
		}
		fmt.Printf("%s can sign in with the password alone.\n", user.Username)
	case "admin", "not-admin":
		if err := db.SetAdmin(ctx, user.ID, action == "admin"); err != nil {
			return err
		}
		if action == "admin" {
			fmt.Printf("%s is an admin now. A second step for signing in is a good idea for them.\n", user.Username)
		} else {
			fmt.Printf("%s is no longer an admin.\n", user.Username)
		}
	case "disable", "enable":
		if err := db.SetDisabled(ctx, user.ID, action == "disable"); err != nil {
			return err
		}
		fmt.Printf("%s is %sd.\n", user.Username, action)
	case "delete":
		jobs, err := db.DeleteUser(ctx, user.ID)
		if err != nil {
			return err
		}
		for _, id := range jobs {
			if err := os.RemoveAll(filepath.Join(*dataDir, "jobs", id)); err != nil {
				return err
			}
		}
		fmt.Printf("Deleted %s and %d songs.\n", user.Username, len(jobs))
	default:
		flags.Usage()
		return errUsage
	}
	return nil
}

func listUsers(ctx context.Context, db *store.Store) error {
	users, err := db.Users(ctx)
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "NAME\tCREATED\tSTATE\tSIGN-IN\tROLE")
	for _, user := range users {
		state := "active"
		if user.Disabled {
			state = "disabled"
		}
		security, err := db.Security(ctx, user.ID)
		if err != nil {
			return err
		}
		role := "user"
		if admin, err := db.IsAdmin(ctx, user.ID); err != nil {
			return err
		} else if admin {
			role = "admin"
		}
		steps := "password"
		if security.SecondStep() {
			steps = "two steps"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", user.Username, user.CreatedAt.Format(time.DateOnly), state, steps, role)
	}
	return table.Flush()
}

// askPassword returns the hash of a new password.
func askPassword(ctx context.Context, username string) (string, error) {
	var password string
	if stdin := int(os.Stdin.Fd()); term.IsTerminal(stdin) {
		read := func(prompt string) (string, error) {
			fmt.Fprint(os.Stderr, prompt)
			data, err := term.ReadPassword(stdin)
			fmt.Fprintln(os.Stderr)
			return string(data), err
		}
		first, err := read("New password: ")
		if err != nil {
			return "", err
		}
		second, err := read("Again: ")
		if err != nil {
			return "", err
		}
		if first != second {
			return "", errors.New("the passwords differ")
		}
		password = first
	} else {
		line, err := bufio.NewReader(io.LimitReader(os.Stdin, 4<<10)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		password = strings.TrimRight(line, "\r\n")
	}
	if err := auth.CheckPassword(password, username); err != nil {
		return "", err
	}
	return auth.Hash(ctx, password)
}

func cmdInvite(ctx context.Context, args []string) error {
	flags := newFlags("invite", "[options]", "Create an invite code. Each code makes one account.")
	dataDir := flags.String("data-dir", webDir(), "the web application's data `folder`")
	note := flags.String("note", "", "a `reminder` for yourself, such as who it is for")
	valid := flags.Duration("valid", 7*24*time.Hour, "how long the code can be used")
	if err := noArguments(flags, args); err != nil {
		return err
	}
	if *valid <= 0 {
		return errors.New("-valid must be positive")
	}
	privateFiles()
	db, err := store.Open(ctx, *dataDir)
	if err != nil {
		return err
	}
	defer db.Close()
	code, err := db.CreateInvite(ctx, *note, *valid)
	if err != nil {
		return err
	}
	fmt.Println(code)
	fmt.Fprintf(os.Stderr, "Can be used once, until %s. It is not stored and can't be shown again.\n", time.Now().Add(*valid).Format("2 January 2006 15:04"))
	return nil
}
