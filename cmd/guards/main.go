// Command guards proves that the tests can fail. It takes away one guard at a
// time, in a copy of the code, and runs the test that should notice. A guard
// that can be removed without a red test is reported, and the command fails.
//
// It needs TEST_DATABASE_URL and TEST_REDIS_URL. Every run gets an empty
// database, because some guards are in the schema.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func main() {
	log.SetFlags(0)
	workers := flag.Int("workers", 3, "guards to try at the same time")
	only := flag.String("only", "", "try only guards whose name contains this")
	verbose := flag.Bool("v", false, "show why each test failed")
	flag.Parse()
	if err := run(context.Background(), *workers, *only, *verbose); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, workers int, only string, verbose bool) error {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" || os.Getenv("TEST_REDIS_URL") == "" {
		return errors.New("TEST_DATABASE_URL and TEST_REDIS_URL must be set")
	}
	var chosen []guard
	for _, g := range guards {
		if strings.Contains(g.name, only) {
			chosen = append(chosen, g)
		}
	}
	if len(chosen) == 0 {
		return fmt.Errorf("no guard is called %q", only)
	}
	list, err := exec.CommandContext(ctx, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return fmt.Errorf("list files: %w", err)
	}
	files := strings.Split(strings.TrimRight(string(list), "\x00"), "\x00")
	root, err := os.MkdirTemp("", "guards")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(root) }()

	// With every guard in place each test must pass, or a red test below would
	// mean nothing.
	tests := map[string][]string{}
	for _, g := range chosen {
		if !slices.Contains(tests[g.pkg], g.test) {
			tests[g.pkg] = append(tests[g.pkg], g.test)
		}
	}
	trees := make([]tree, workers)
	for i := range trees {
		trees[i] = tree{dir: filepath.Join(root, fmt.Sprint(i)), base: base}
		if err := trees[i].copy(files); err != nil {
			return err
		}
	}
	var mu sync.Mutex
	var broken []error
	share(trees, slices.Collect(maps.Keys(tests)), func(t tree, pkg string) {
		out, err := t.test(ctx, pkg, strings.Join(tests[pkg], "|"))
		if err != nil || strings.Contains(out, "--- SKIP") {
			mu.Lock()
			defer mu.Unlock()
			broken = append(broken, fmt.Errorf("the tests of %s must pass before a guard is removed:\n%s", pkg, out))
		}
	})
	if len(broken) > 0 {
		return errors.Join(broken...)
	}
	log.Printf("the tests of %d packages pass with every guard in place", len(tests))

	var missed []string
	share(trees, chosen, func(t tree, g guard) {
		problem, out := t.try(ctx, g)
		mu.Lock()
		defer mu.Unlock()
		if problem != "" {
			missed = append(missed, g.name)
			log.Printf("NOT PROVED  %s: %s\n%s", g.name, problem, out)
			return
		}
		log.Printf("noticed     %s (%s)", g.name, g.test)
		if verbose {
			log.Print(out)
		}
	})
	if len(missed) > 0 {
		return fmt.Errorf("%d of %d guards can be removed without the right test failing", len(missed), len(chosen))
	}
	log.Printf("%d guards removed one at a time, and a test noticed each", len(chosen))
	return nil
}

// share gives each item to the next free tree and waits until all are done.
func share[T any](trees []tree, items []T, fn func(tree, T)) {
	jobs := make(chan T)
	var wg sync.WaitGroup
	for _, t := range trees {
		wg.Go(func() {
			for item := range jobs {
				fn(t, item)
			}
		})
	}
	for _, item := range items {
		jobs <- item
	}
	close(jobs)
	wg.Wait()
}

// tree is a copy of the repository to break.
type tree struct{ dir, base string }

func (t tree) copy(files []string) error {
	for _, name := range files {
		body, err := os.ReadFile(name)
		if errors.Is(err, os.ErrNotExist) {
			continue // deleted, but not yet committed
		}
		if err != nil {
			return err
		}
		to := filepath.Join(t.dir, name)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(to, body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// try removes a guard, runs its test and puts the guard back. It returns what
// is wrong, or nothing if the test failed for the expected reason.
func (t tree) try(ctx context.Context, g guard) (problem, out string) {
	for _, e := range g.edits {
		path := filepath.Join(t.dir, e.file)
		whole, err := os.ReadFile(path)
		if err != nil {
			return err.Error(), ""
		}
		text := strings.ReplaceAll(string(whole), "\r\n", "\n")
		if n := strings.Count(text, e.old); n != 1 {
			return fmt.Sprintf("the guard is in %s %d times, expected once: update cmd/guards", e.file, n), ""
		}
		if err := os.WriteFile(path, []byte(strings.Replace(text, e.old, e.new, 1)), 0o644); err != nil {
			return err.Error(), ""
		}
		defer func() {
			if err := os.WriteFile(path, whole, 0o644); err != nil {
				log.Fatal(err) // later results would be wrong
			}
		}()
	}
	out, err := t.test(ctx, g.pkg, g.test)
	switch {
	case err == nil:
		return "the test still passes", out
	case !strings.Contains(out, "--- FAIL: "+g.test):
		return "the test did not run", out
	case !strings.Contains(out, g.want):
		return fmt.Sprintf("the test failed, but not with %q", g.want), out
	}
	return "", out
}

// test runs tests of one package on an empty database.
func (t tree) test(ctx context.Context, pkg, names string) (string, error) {
	address, drop, err := emptyDatabase(ctx, t.base)
	if err != nil {
		return "", err
	}
	defer drop()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-count=1", "-trimpath", "-v", "-timeout=2m", "-run", "^("+names+")$", "./"+pkg)
	cmd.Dir = t.dir
	cmd.Env = append(os.Environ(), "TEST_DATABASE_URL="+address)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func emptyDatabase(ctx context.Context, base string) (address string, drop func(), err error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", nil, fmt.Errorf("parse TEST_DATABASE_URL: %w", err)
	}
	name := "guards_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec := func(sql string) error {
		conn, err := pgx.Connect(ctx, base)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close(ctx) }()
		_, err = conn.Exec(ctx, sql)
		return err
	}
	if err := exec(`CREATE DATABASE ` + name); err != nil {
		return "", nil, fmt.Errorf("create database: %w", err)
	}
	u.Path = "/" + name
	return u.String(), func() {
		if err := exec(`DROP DATABASE ` + name + ` WITH (FORCE)`); err != nil {
			log.Printf("drop %s: %v", name, err)
		}
	}, nil
}
