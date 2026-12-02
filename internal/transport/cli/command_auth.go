package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"io"
	"strings"
)

func (a *App) runAuthLogin(args []string) error {
	fs := a.newFlagSet("auth login")

	var (
		baseURL       string
		username      string
		password      string
		passwordStdin bool
		jsonOut       bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.StringVar(&username, "username", "", "login username")
	fs.StringVar(&password, "password", "", "login password")
	fs.BoolVar(&passwordStdin, "password-stdin", false, "read the password from the first line of standard input")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}

	username = strings.TrimSpace(username)
	if username == "" {
		return errors.New("`--username` is required")
	}
	if passwordStdin {
		var passwordSupplied bool
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "password" {
				passwordSupplied = true
			}
		})
		if passwordSupplied {
			return errors.New("`--password` and `--password-stdin` cannot be used together")
		}
		line, err := bufio.NewReader(a.stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return errors.New("could not read password from stdin")
		}
		password = line
	}
	password = strings.TrimSpace(password)
	if password == "" {
		return errors.New("provide a non-empty password with `--password` or `--password-stdin`")
	}

	session, client, err := a.resolveClient(baseURL, false)
	if err != nil {
		return err
	}

	loginResult, err := client.Login(context.Background(), username, password)
	if err != nil {
		return err
	}

	session.Username = strings.TrimSpace(loginResult.Username)
	if session.Username == "" {
		session.Username = username
	}
	session.Token = strings.TrimSpace(loginResult.Token)
	if err := SaveSession(session); err != nil {
		return err
	}

	if jsonOut {
		return a.printJSON(loginResult)
	}

	a.printMessage("output.auth.login.succeeded", messageArgs{"username": session.Username, "userID": loginResult.UserInfo.ID})
	return nil
}

func (a *App) runAuthStatus(args []string) error {
	fs := a.newFlagSet("auth status")

	var (
		baseURL string
		jsonOut bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}

	session, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	ok, err := client.AuthStatus(context.Background())
	if err != nil {
		return err
	}

	result := map[string]any{
		"baseUrl":  session.BaseURL,
		"username": session.Username,
		"loggedIn": ok,
	}
	if jsonOut {
		if err := a.printJSON(result); err != nil {
			return err
		}
		if !ok {
			return errors.New("current session is not logged in")
		}
		return nil
	}

	a.printf("logged_in=%t username=%s base_url=%s\n", ok, session.Username, session.BaseURL)
	if !ok {
		return errors.New("current session is not logged in")
	}
	return nil
}

func (a *App) runAuthWhoAmI(args []string) error {
	fs := a.newFlagSet("auth whoami")

	var (
		baseURL string
		jsonOut bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}

	_, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	user, err := client.WhoAmI(context.Background())
	if err != nil {
		return err
	}

	if jsonOut {
		return a.printJSON(user)
	}

	a.printf("id=%d username=%s nickname=%s status=%s\n", user.ID, user.Username, user.Nickname, user.Status)
	return nil
}

func (a *App) runAuthLogout(args []string) error {
	fs := a.newFlagSet("auth logout")

	var (
		baseURL string
		dryRun  bool
	)
	fs.StringVar(&baseURL, "base-url", "", "API base url")
	fs.BoolVar(&dryRun, "dry-run", false, "preview only, do not commit changes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ensureNoExtraArgs(fs); err != nil {
		return err
	}

	session, client, err := a.resolveClient(baseURL, true)
	if err != nil {
		return err
	}

	if err := client.Logout(context.Background(), dryRun); err != nil {
		return err
	}
	if dryRun {
		a.printMessage("output.auth.logout.preview", nil)
		return nil
	}

	session.Username = ""
	session.Token = ""
	if err := SaveSession(session); err != nil {
		return err
	}

	a.printMessage("output.auth.logout.succeeded", nil)
	return nil
}
