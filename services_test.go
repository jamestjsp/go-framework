package laravel_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/event"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// tally is a test application's own services, which record what reached
// them, and as whom.
type tally struct {
	mu   sync.Mutex
	seen []string
}

func (s *tally) record(what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen = append(s.seen, what)
}

func (s *tally) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.seen)
}

// tallyFrom is the application's services.From.
func tallyFrom(ctx context.Context) *tally {
	return laravel.ServicesOf[*tally](ctx)
}

// teller is the user type that the tally application logs in.
type teller struct {
	ID   int64
	Name string
}

func (t teller) AuthIdentifier() string { return fmt.Sprint(t.ID) }

func (t teller) AuthPassword() string { return "" }

func (t teller) AuthRememberToken() string { return "" }

// as names the user that ctx logs in, or "nobody".
func as(ctx context.Context) string {
	if auth.ID(ctx) == "" {
		return "nobody"
	}

	return auth.User[teller](ctx).Name
}

type tallyJob struct{}

func (tallyJob) Handle(ctx context.Context) error {
	tallyFrom(ctx).record("job as " + as(ctx))

	return nil
}

type tallied struct{}

type tallyCommand struct{}

func (tallyCommand) Name() string        { return "tally:record" }
func (tallyCommand) Description() string { return "Record the command in the tally" }

func (tallyCommand) Run(ctx context.Context, _ *console.Console) error {
	tallyFrom(ctx).record("command as " + as(ctx))

	return nil
}

// tallyOptions builds an application with services s, whose POST
// /api/tally records the handler, then dispatches an event and a job on
// the sync connection.
func tallyOptions(s *tally) laravel.Options {
	return laravel.Options{
		Config:   laraveltest.Config(),
		Jobs:     []any{tallyJob{}},
		Services: func(*config.Env, *laravel.App) any { return s },
		Listeners: []laravel.Listener{laravel.Listen(func(ctx context.Context, _ tallied) error {
			tallyFrom(ctx).record("listener as " + as(ctx))

			return nil
		})},
		Commands: []laravel.Command{tallyCommand{}},
		Routes: laravel.Routes{API: func(route *routing.Router, _ *config.Config) {
			route.Post("/tally", func(r *web.Request) *web.Response {
				tallyFrom(r).record("handler as " + as(r))
				if err := event.Dispatch(r, tallied{}); err != nil {
					return web.Fail(err)
				}
				if _, err := queue.Dispatch(r, tallyJob{}); err != nil {
					return web.Fail(err)
				}

				return web.NoContent()
			})
		}},
	}
}

func TestJobsListenersAndCommandsReachTheServicesAndUserThroughTheirContext(t *testing.T) {
	s := &tally{}
	client := laraveltest.New(t, tallyOptions(s))
	taylor := &teller{ID: 7, Name: "Taylor"}

	client.ActingAs(taylor).PostJSON("/api/tally", nil).AssertNoContent()
	client.Command("tally:record").AssertSuccessful()
	client.Attempt(tallyJob{}).AssertSucceeded()
	if err := (tallyJob{}).Handle(client.ActingAs(taylor).Context()); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"handler as Taylor",
		"listener as Taylor",
		// A job doesn't carry the dispatcher's user, even on the sync
		// connection.
		"job as nobody",
		"command as nobody",
		"job as nobody",
		"job as Taylor",
	}
	if got := s.recorded(); !slices.Equal(got, want) {
		t.Errorf("the services recorded %q, want %q", got, want)
	}
}

func TestParallelClientsReachTheirOwnServices(t *testing.T) {
	for _, name := range []string{"Bookings", "Invoices"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := &tally{}
			client := laraveltest.New(t, tallyOptions(s))

			for range 20 {
				client.PostJSON("/api/tally", nil).AssertNoContent()
			}
			client.Command("tally:record").AssertSuccessful()

			if got := tallyFrom(client.Context()); got != s {
				t.Error("client.Context() reached another application's services")
			}
			if got := len(s.recorded()); got != 61 {
				t.Errorf("the services recorded %d calls, want the 61 that this client made", got)
			}
		})
	}
}

// closingServices are services that query the database as they close.
type closingServices struct {
	app    *laravel.App
	closes int
	query  error
}

var errServicesClose = errors.New("the services failed to close")

func (s *closingServices) Close() error {
	s.closes++
	_, s.query = db.Exec(s.app.Context(context.Background()), "select 1")

	return errServicesClose
}

func TestClosingTheAppClosesItsServicesBeforeTheDatabase(t *testing.T) {
	s := &closingServices{}
	cfg := laraveltest.Config()
	cfg.Database.URL = "sqlite::memory:"
	app, err := laravel.New(laravel.Options{
		Config:  cfg,
		Drivers: []db.Driver{sqlite.Driver},
		Services: func(_ *config.Env, app *laravel.App) any {
			s.app = app

			return s
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := app.Close(); !errors.Is(err, errServicesClose) {
		t.Errorf("Close returned %v, want the services' error", err)
	}
	if s.closes != 1 || s.query != nil {
		t.Errorf("Close closed the services %d times, and their query returned %v, want once and nil", s.closes, s.query)
	}
}

func TestServicesOfAContextWithoutTheApplicationPanicsWithTheFix(t *testing.T) {
	defer func() {
		message, _ := recover().(string)
		if want := "laravel.ServicesOf needs the application's context"; !strings.HasPrefix(message, want) {
			t.Errorf("the panic was %q, want one that starts %q", message, want)
		}
	}()

	tallyFrom(t.Context())
}
