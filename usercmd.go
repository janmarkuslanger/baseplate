package baseplate

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	netmail "net/mail"
	"strings"

	"github.com/janmarkuslanger/baseplate/internal/auth"
	"github.com/janmarkuslanger/baseplate/storage"
)

const userUsage = "usage: user add [-name NAME] EMAIL | user passwd EMAIL | user remove EMAIL"

// minPassword is the shortest password of an admin user, in characters.
const minPassword = 10

// userCmd manages admin users. It works on the store directly, so changes
// apply at once to a server running on the same database.
func (a *App) userCmd(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(userUsage)
	}
	switch args[0] {
	case "add":
		return a.userAdd(ctx, args[1:], stdin, stdout)
	case "passwd":
		return a.userPasswd(ctx, args[1:], stdin, stdout)
	case "remove":
		return a.userRemove(ctx, args[1:], stdout)
	}
	return fmt.Errorf("unknown command %q – %s", "user "+args[0], userUsage)
}

func (a *App) userAdd(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	fsys := flag.NewFlagSet("user add", flag.ContinueOnError)
	name := fsys.String("name", "", "display name")
	if err := fsys.Parse(args); err != nil {
		return err
	}
	email := fsys.Arg(0)
	if addr, err := netmail.ParseAddress(email); err != nil || addr.Address != email {
		return fmt.Errorf("invalid e-mail address %q – usage: user add [-name NAME] EMAIL", email)
	}
	hash, err := readPassword(stdin, stdout)
	if err != nil {
		return err
	}
	u := &storage.User{Email: email, Name: *name, PasswordHash: hash}
	if err := a.Registry.Store.CreateUser(ctx, u); err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	fmt.Fprintf(stdout, "\nuser %s created\n", u.Email)
	return nil
}

func (a *App) userPasswd(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	u, err := a.userArg(ctx, "passwd", args)
	if err != nil {
		return err
	}
	hash, err := readPassword(stdin, stdout)
	if err != nil {
		return err
	}
	if err := a.Registry.Store.SetPassword(ctx, u.ID, hash); err != nil {
		return fmt.Errorf("set password of %s: %w", u.Email, err)
	}
	fmt.Fprintf(stdout, "\npassword of %s changed, all sessions ended\n", u.Email)
	fmt.Fprintln(stdout, "note: API keys of the user keep working; revoke them in the admin")
	return nil
}

func (a *App) userRemove(ctx context.Context, args []string, stdout io.Writer) error {
	u, err := a.userArg(ctx, "remove", args)
	if err != nil {
		return err
	}
	if err := a.Registry.Store.DeleteUser(ctx, u.ID); err != nil {
		return fmt.Errorf("remove user %s: %w", u.Email, err)
	}
	fmt.Fprintf(stdout, "user %s removed with all sessions and API keys\n", u.Email)
	return nil
}

// userArg returns the existing user named by the only argument of
// `user <cmd> EMAIL`.
func (a *App) userArg(ctx context.Context, cmd string, args []string) (*storage.User, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("usage: user %s EMAIL", cmd)
	}
	u, err := a.Registry.Store.GetUserByEmail(ctx, args[0])
	if errors.Is(err, storage.ErrNotFound) {
		return nil, fmt.Errorf("no user with e-mail address %q", args[0])
	}
	if err != nil {
		return nil, fmt.Errorf("get user %s: %w", args[0], err)
	}
	return u, nil
}

// readPassword prompts for a password, reads it from the first line of
// stdin and returns its hash.
func readPassword(stdin io.Reader, stdout io.Writer) (hash string, err error) {
	fmt.Fprintf(stdout, "password (min. %d characters): ", minPassword)
	pw, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}
	pw = strings.TrimRight(pw, "\r\n")
	if len([]rune(pw)) < minPassword {
		return "", fmt.Errorf("password must have at least %d characters", minPassword)
	}
	return auth.HashPassword(pw), nil
}
