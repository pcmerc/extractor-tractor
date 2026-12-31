package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/coach"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/mail"
	"github.com/pcmerc/extractor-tractor/internal/musicai"
	"github.com/pcmerc/extractor-tractor/internal/store"
	"github.com/pcmerc/extractor-tractor/internal/web"
)

func webDir() string { return filepath.Join(defaultDir(), "web") }

func cmdServe(ctx context.Context, args []string) error {
	flags := newFlags("serve", "[options]", "Run the web application.")
	addr := flags.String("addr", "127.0.0.1:8080", "`address` to listen on")
	config := web.Config{}
	flags.StringVar(&config.PublicURL, "public-url", "http://localhost:8080", "the `address` people type in; must be https unless it is this machine")
	flags.StringVar(&config.DataDir, "data-dir", webDir(), "`folder` for accounts and songs")
	flags.StringVar(&config.Registration, "registration", web.RegistrationInvite, "who can create an account: invite, open or closed")
	flags.StringVar(&config.Sharing, "sharing", web.SharingAccounts, "who can open a link that a user made to a song: accounts (people who are signed in), anyone or off")
	proxies := flags.String("trusted-proxies", "", "comma-separated `networks` of your reverse proxies, whose X-Forwarded-For is believed")
	upload := flags.Int64("max-upload-mb", 200, "largest upload in MB")
	flags.DurationVar(&config.MaxDuration, "max-length", 15*time.Minute, "longest recording")
	flags.DurationVar(&config.Quota.KeepFor, "keep-for", 7*24*time.Hour, "delete songs after this long, unless their user keeps them")
	flags.IntVar(&config.Quota.Active, "max-active", 2, "songs one user can have waiting or running")
	flags.IntVar(&config.Quota.Stored, "max-stored", 20, "songs one user can have in their library")
	flags.IntVar(&config.Quota.Kept, "max-kept", 10, "songs of these that one user can keep for as long as they like; 0 turns that off")
	flags.IntVar(&config.Quota.Daily, "max-daily", 10, "songs one user can add per day")
	flags.IntVar(&config.Quota.Queue, "max-queue", 50, "songs waiting for all users together")
	flags.IntVar(&config.Parallel, "parallel", 1, "songs to separate at the same time")
	disk := flags.Int64("min-free-gb", 5, "refuse uploads when less disk space than this is left")
	var backend backendOptions
	backend.add(flags)

	var llm coach.Config
	flags.StringVar(&llm.Provider, "coach", "", "turn on the practice coach: \"openai\" for any compatible server (Ollama, LM Studio, vLLM, ...) or \"anthropic\"")
	flags.StringVar(&llm.URL, "coach-url", "", "API `address` of the coach's model, such as http://localhost:11434/v1")
	flags.StringVar(&llm.Model, "coach-model", "", "`name` of the coach's model")
	llmKey := flags.String("coach-key-file", "", "`file` with the API key for the coach's model")
	flags.BoolVar(&llm.Insecure, "coach-insecure", false, "allow an unencrypted http address on another machine (private networks only)")
	flags.IntVar(&config.CoachDaily, "coach-daily", 50, "questions one user can ask per day")
	musicAI := flags.Bool("music-ai", false, "let users have guitar tracks split into lead and rhythm by Music.AI, an outside service that they pay with keys of their own")
	var letters mail.Config
	flags.StringVar(&letters.Server, "mail-server", "", "your mail server's `address`, such as smtp://user@mail.example.com:587 or smtps://user@mail.example.com:465, so that users can get a link to a new password")
	flags.StringVar(&letters.From, "mail-from", "", "the sender's `address`, such as \"Stems <stems@example.com>\"")
	mailPassword := flags.String("mail-password-file", "", "`file` with the password for the mail server")
	flags.BoolVar(&letters.Insecure, "mail-insecure", false, "allow an unencrypted connection to a mail server on another machine (private networks only)")
	if err := noArguments(flags, args); err != nil {
		return err
	}

	config.MaxUpload = *upload << 20
	config.MinFreeDisk = *disk << 30
	backend.parallel = config.Parallel
	for part := range strings.SplitSeq(*proxies, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(part)
		if err != nil {
			return fmt.Errorf("-trusted-proxies: %w", err)
		}
		config.TrustedProxies = append(config.TrustedProxies, prefix)
	}
	if llm.Provider != "" {
		var err error
		if *llmKey != "" {
			if llm.Key, err = readSecret(*llmKey); err != nil {
				return err
			}
		}
		if config.Coach, err = coach.New(llm); err != nil {
			return err
		}
		slog.Info("practice coach is on", "answers from", config.Coach.Where)
	}
	if letters.Server != "" {
		var err error
		if *mailPassword != "" {
			if letters.Password, err = readSecret(*mailPassword); err != nil {
				return err
			}
		}
		if config.Mail, err = mail.New(letters); err != nil {
			return err
		}
		slog.Info("users can get a link to a new password by mail")
	}
	if *musicAI {
		config.MusicAI = musicai.New(musicai.Address)
		slog.Info("users can send guitar tracks to Music.AI")
	}

	privateFiles()
	db, err := store.Open(ctx, config.DataDir)
	if err != nil {
		return err
	}
	defer db.Close()
	separator, done, err := backend.open()
	if err != nil {
		return err
	}
	defer done()
	if local, ok := separator.(*engine.Local); ok {
		go backend.logDevice(ctx, local)
	}
	app, err := web.New(config, db, separator)
	if err != nil {
		return err
	}
	if users, err := db.Users(ctx); err != nil {
		return err
	} else if len(users) == 0 && config.Registration != web.RegistrationOpen {
		slog.Info("there are no accounts yet; add one with \"extractor-tractor user add NAME\" or \"extractor-tractor invite\"")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	worker := make(chan error, 1)
	go func() {
		err := app.Run(ctx)
		if err != nil {
			cancel() // no use in taking uploads that nobody processes
		}
		worker <- err
	}()
	err = listen(ctx, *addr, app, "", "", "open "+config.PublicURL)
	cancel()
	return errors.Join(err, <-worker)
}

func cmdEngine(ctx context.Context, args []string) error {
	flags := newFlags("engine", "-token-file FILE [options]", "Offer this machine's separation engine to other machines, for use with their -backend option.")
	addr := flags.String("addr", "127.0.0.1:9443", "`address` to listen on")
	tokenFile := flags.String("token-file", "", "`file` with the token that clients must present; created with a random token if it doesn't exist")
	cert := flags.String("tls-cert", "", "certificate `file`, to serve https")
	key := flags.String("tls-key", "", "private key `file` of the certificate")
	upload := flags.Int64("max-upload-mb", 500, "largest upload in MB")
	length := flags.Duration("max-length", 30*time.Minute, "longest recording")
	jobs := flags.Int("max-jobs", 8, "songs held at once, including waiting ones")
	parallel := flags.Int("parallel", 1, "songs to separate at the same time")
	var local localOptions
	local.add(flags)
	if err := noArguments(flags, args); err != nil {
		return err
	}
	if *tokenFile == "" {
		return errors.New("-token-file is required; the file is created if it doesn't exist")
	}
	if (*cert == "") != (*key == "") {
		return errors.New("-tls-cert and -tls-key belong together")
	}
	privateFiles()
	if err := createToken(*tokenFile); err != nil {
		return err
	}
	token, err := readSecret(*tokenFile)
	if err != nil {
		return err
	}
	local.parallel = *parallel
	backend, err := local.open()
	if err != nil {
		return err
	}
	defer backend.Close()
	if err := backend.Check(ctx); err != nil {
		return err
	}
	warnWithoutBars(backend)
	go local.logDevice(ctx, backend)
	server, err := engine.NewServer(backend, token, local.work, engine.ServerLimits{
		MaxUpload: *upload << 20, MaxDuration: *length, MaxJobs: *jobs, Abandoned: 2 * time.Minute,
	})
	if err != nil {
		return err
	}
	defer server.Close()
	if host, _, err := net.SplitHostPort(*addr); err == nil && *cert == "" {
		if ip, err := netip.ParseAddr(host); host != "localhost" && (err != nil || !ip.IsLoopback()) {
			slog.Warn("serving plain http beyond this machine: recordings and the token can be read on the way; use -tls-cert and -tls-key unless the network is private")
		}
	}
	return listen(ctx, *addr, server.Handler(), *cert, *key, "engine is ready")
}

// createToken writes a new random token to path, unless there is a file already.
func createToken(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return nil
	}
	// Written elsewhere first, so that a client never reads half a token. Link
	// fails if another engine was quicker, whose token then counts.
	file, err := os.CreateTemp(filepath.Dir(path), ".token-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = fmt.Fprintln(file, auth.NewSecret())
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := os.Link(file.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	slog.Info("created a new token for clients", "file", path)
	return nil
}

// listen serves until ctx ends, then gives open requests a moment to finish.
func listen(ctx context.Context, addr string, handler http.Handler, cert, key, ready string) error {
	server := httpx.NewServer(handler)
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		grace, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if server.Shutdown(grace) != nil {
			server.Close()
		}
	}()
	slog.Info(ready, "listening", listener.Addr().String())
	if cert != "" {
		err = server.ServeTLS(listener, cert, key)
	} else {
		err = server.Serve(listener)
	}
	if errors.Is(err, http.ErrServerClosed) {
		<-stopped
		return nil
	}
	return err
}

// cmdHealth is for container health checks, where no other tool may exist.
func cmdHealth(ctx context.Context, args []string) error {
	flags := newFlags("health", "[URL]", "Succeed if a running server answers.")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	address := "http://127.0.0.1:8080/healthz"
	if len(rest) > 0 {
		address = rest[0]
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("server answered %s", resp.Status)
	}
	return nil
}
