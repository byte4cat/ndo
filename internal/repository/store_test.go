package repository_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	sqlitemigrate "github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/byte4cat/ndo/internal/domain"
	"github.com/byte4cat/ndo/internal/repository"
	"github.com/byte4cat/ndo/internal/testutil"
)

func newTask(t *testing.T, clock *testutil.Clock, shortID domain.ShortID, text string) domain.Task {
	t.Helper()
	id, err := domain.NewTaskID()
	require.NoError(t, err)
	return domain.Task{
		ID:        id,
		ShortID:   shortID,
		Text:      text,
		Actor:     domain.Actor_Human,
		CreatedAt: clock.Now(),
	}
}

func TestStore_Open_ConcurrentNewDatabase(t *testing.T) {
	ctx := context.Background()
	path := testutil.DBPath(t)

	const openers = 8
	var wg sync.WaitGroup
	errs := make([]error, openers)
	for i := range openers {
		wg.Go(func() {
			store, err := repository.Open(ctx, path)
			if err != nil {
				errs[i] = err
				return
			}
			// Each opener writes, so a half-created schema would show up.
			id, err := domain.NewTaskID()
			if err != nil {
				errs[i] = err
				return
			}
			task := domain.Task{
				ID: id, Text: fmt.Sprintf("task %d", i),
				Actor: domain.Actor_Human, CreatedAt: testutil.NewClock().Now(),
			}
			errs[i] = repository.NewTaskRepository(store).Create(ctx, task)
			if closeErr := store.Close(); errs[i] == nil {
				errs[i] = closeErr
			}
		})
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "opener %d", i)
	}

	store := testutil.OpenStore(t, path)
	tasks, err := repository.NewTaskRepository(store).List(ctx, domain.TaskQuery{AllProjects: true, AllBranches: true})
	require.NoError(t, err)
	assert.Len(t, tasks, openers)
}

func TestTaskRepository_Renumber(t *testing.T) {
	ctx := context.Background()
	store := testutil.OpenStore(t, testutil.DBPath(t))
	repo := repository.NewTaskRepository(store)
	clock := testutil.NewClock()

	oldest := newTask(t, clock, 7, "oldest")
	done := newTask(t, clock, 3, "done")
	done.DoneAt = clock.Now()
	newest := newTask(t, clock, 1, "newest")
	for _, task := range []domain.Task{newest, done, oldest} {
		require.NoError(t, repo.Create(ctx, task))
	}

	require.NoError(t, repo.Renumber(ctx))

	testCases := []struct {
		Name     string
		ID       domain.TaskID
		Expected domain.ShortID
	}{
		{Name: "oldest pending is 1", ID: oldest.ID, Expected: 1},
		{Name: "next pending is 2", ID: newest.ID, Expected: 2},
		{Name: "done loses its number", ID: done.ID, Expected: 0},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			got, err := repo.Get(ctx, tc.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.Expected, got.ShortID)
		})
	}
}

func TestTaskRepository_FindByIDPrefix(t *testing.T) {
	ctx := context.Background()
	store := testutil.OpenStore(t, testutil.DBPath(t))
	repo := repository.NewTaskRepository(store)
	clock := testutil.NewClock()

	a := newTask(t, clock, 1, "a")
	a.ID = "abcd1111-0000-4000-8000-000000000000"
	b := newTask(t, clock, 2, "b")
	b.ID = "abcd2222-0000-4000-8000-000000000000"
	require.NoError(t, repo.Create(ctx, a))
	require.NoError(t, repo.Create(ctx, b))

	testCases := []struct {
		Name     string
		Prefix   string
		Expected int
	}{
		{Name: "shared prefix", Prefix: "abcd", Expected: 2},
		{Name: "unique prefix", Prefix: "abcd1", Expected: 1},
		{Name: "LIKE wildcard is literal", Prefix: "abc%", Expected: 0},
		{Name: "LIKE underscore is literal", Prefix: "abc_", Expected: 0},
		{Name: "no match", Prefix: "ffff", Expected: 0},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			got, err := repo.FindByIDPrefix(ctx, tc.Prefix)
			require.NoError(t, err)
			assert.Len(t, got, tc.Expected)
		})
	}
}

func TestTaskRepository_UpdateDelete_NotFound(t *testing.T) {
	ctx := context.Background()
	store := testutil.OpenStore(t, testutil.DBPath(t))
	repo := repository.NewTaskRepository(store)
	missing := newTask(t, testutil.NewClock(), 0, "missing")

	assert.ErrorIs(t, repo.Update(ctx, missing), domain.ErrNotFound)
	assert.ErrorIs(t, repo.Delete(ctx, missing.ID), domain.ErrNotFound)
	_, err := repo.Get(ctx, missing.ID)
	assert.ErrorIs(t, err, domain.ErrNotFound)
}

func TestBackupper_Backup(t *testing.T) {
	ctx := context.Background()
	store := testutil.OpenStore(t, testutil.DBPath(t))
	repo := repository.NewTaskRepository(store)
	require.NoError(t, repo.Create(ctx, newTask(t, testutil.NewClock(), 1, "keep me")))
	target := filepath.Join(t.TempDir(), "backup.db")

	require.NoError(t, repository.NewBackupper(store).Backup(ctx, target))

	copied := testutil.OpenStore(t, target)
	tasks, err := repository.NewTaskRepository(copied).List(ctx, domain.TaskQuery{AllProjects: true, AllBranches: true})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	assert.Equal(t, "keep me", tasks[0].Text)

	t.Run("existing target is refused", func(t *testing.T) {
		err := repository.NewBackupper(store).Backup(ctx, target)
		assert.ErrorIs(t, err, domain.ErrAlreadyExists)
	})
}

// Migration versions, from the file names in migrations/.
const (
	migrationInitSchema     = 20261217150726
	migrationAddDescription = 20261218040117
	migrationAddStarted     = 20261218045115
)

// migrateTo brings the database at path to version, up or down, with the
// migration files on disk.
func migrateTo(t *testing.T, path string, version uint) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	driver, err := sqlitemigrate.WithInstance(db, &sqlitemigrate.Config{})
	require.NoError(t, err)
	source, err := iofs.New(os.DirFS("migrations"), ".")
	require.NoError(t, err)
	m, err := migrate.NewWithInstance("iofs", source, "sqlite", driver)
	require.NoError(t, err)
	if err := m.Migrate(version); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		require.NoError(t, err)
	}
	sourceErr, dbErr := m.Close()
	require.NoError(t, sourceErr)
	require.NoError(t, dbErr)
}

func TestStore_Migrations_KeepTasks(t *testing.T) {
	ctx := context.Background()
	path := testutil.DBPath(t)
	migrateTo(t, path, migrationInitSchema)

	// A database written by the version before descriptions existed.
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO projects (id, root_commit, remote_url, path, created_at)
		VALUES ('p1', 'abc', '', '/src/proj', '2026-12-17T09:00:00.000000000Z')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO tasks (id, short_id, project_id, branch, text, actor, created_at, done_at)
		VALUES ('11111111-0000-4000-8000-000000000000', 1, 'p1', 'main', 'old task', 'agent',
		        '2026-12-17T09:00:01.000000000Z', NULL)`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store, err := repository.Open(ctx, path)
	require.NoError(t, err)
	repo := repository.NewTaskRepository(store)
	task, err := repo.Get(ctx, "11111111-0000-4000-8000-000000000000")
	require.NoError(t, err)
	assert.Equal(t, domain.Task{
		ID: "11111111-0000-4000-8000-000000000000", ShortID: 1, ProjectID: "p1", Branch: "main",
		Text: "old task", Actor: domain.Actor_Agent,
		CreatedAt: testutil.NewClock().Now().Add(time.Second).UTC(),
	}, task, "the task survives the upgrade, with no description")

	task.Description = "- [ ] step"
	require.NoError(t, repo.Update(ctx, task))
	require.NoError(t, store.Close())

	t.Run("down keeps the task without its description", func(t *testing.T) {
		migrateTo(t, path, migrationInitSchema)
		db, err := sql.Open("sqlite", path)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		var text string
		require.NoError(t, db.QueryRowContext(ctx, "SELECT text FROM tasks WHERE short_id = 1").Scan(&text))
		assert.Equal(t, "old task", text)
	})

	t.Run("up again", func(t *testing.T) {
		migrateTo(t, path, migrationAddDescription)
		store := testutil.OpenStore(t, path)
		got, err := repository.NewTaskRepository(store).Get(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, "old task", got.Text)
		assert.Empty(t, got.Description)
	})
}

func TestTaskRepository_Description(t *testing.T) {
	ctx := context.Background()
	path := testutil.DBPath(t)
	store := testutil.OpenStore(t, path)
	repo := repository.NewTaskRepository(store)

	task := newTask(t, testutil.NewClock(), 1, "with body")
	task.Description = "why\n\n- [ ] one\n  - [x] nested"
	require.NoError(t, repo.Create(ctx, task))
	got, err := repo.Get(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, task.Description, got.Description)

	t.Run("an empty description is stored as NULL", func(t *testing.T) {
		got.Description = ""
		require.NoError(t, repo.Update(ctx, got))
		db, err := sql.Open("sqlite", path)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		var stored sql.NullString
		require.NoError(t, db.QueryRowContext(ctx, "SELECT description FROM tasks WHERE id = ?", string(task.ID)).Scan(&stored))
		assert.False(t, stored.Valid)
	})
}

func TestStore_OpenReadOnly(t *testing.T) {
	ctx := context.Background()

	t.Run("a missing database is not created", func(t *testing.T) {
		path := testutil.DBPath(t)
		_, err := repository.OpenReadOnly(ctx, path)
		assert.ErrorIs(t, err, domain.ErrNotFound)
		_, err = os.Stat(filepath.Dir(path))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("reads an existing database and refuses writes", func(t *testing.T) {
		path := testutil.DBPath(t)
		writable := testutil.OpenStore(t, path)
		task := newTask(t, testutil.NewClock(), 1, "existing")
		require.NoError(t, repository.NewTaskRepository(writable).Create(ctx, task))

		store, err := repository.OpenReadOnly(ctx, path)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, store.Close()) })
		repo := repository.NewTaskRepository(store)
		got, err := repo.Get(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, "existing", got.Text)
		assert.Error(t, repo.Create(ctx, newTask(t, testutil.NewClock(), 2, "refused")))
	})
}

func TestStore_Migrations_AddStarted(t *testing.T) {
	ctx := context.Background()
	path := testutil.DBPath(t)
	migrateTo(t, path, migrationAddDescription)

	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO tasks (id, short_id, text, description, actor, created_at, done_at) VALUES
		('11111111-0000-4000-8000-000000000000', 1, 'pending', 'body', 'human', '2026-12-17T09:00:00.000000000Z', NULL),
		('22222222-0000-4000-8000-000000000000', NULL, 'done', NULL, 'agent', '2026-12-17T09:00:01.000000000Z',
		 '2026-12-17T09:00:02.000000000Z')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store, err := repository.Open(ctx, path)
	require.NoError(t, err)
	repo := repository.NewTaskRepository(store)
	pending, err := repo.Get(ctx, "11111111-0000-4000-8000-000000000000")
	require.NoError(t, err)
	assert.Equal(t, "body", pending.Description)
	assert.Equal(t, domain.TaskStatus_Pending, pending.Status())
	done, err := repo.Get(ctx, "22222222-0000-4000-8000-000000000000")
	require.NoError(t, err)
	assert.Equal(t, domain.TaskStatus_Done, done.Status())
	assert.True(t, done.StartedAt.IsZero())

	pending.StartedAt, pending.StartedBy = testutil.NewClock().Now(), domain.Actor_Agent
	require.NoError(t, repo.Update(ctx, pending))
	got, err := repo.Get(ctx, pending.ID)
	require.NoError(t, err)
	assert.Equal(t, pending.StartedAt.UTC(), got.StartedAt)
	assert.Equal(t, domain.Actor_Agent, got.StartedBy)
	assert.Equal(t, domain.TaskStatus_InProgress, got.Status())
	require.NoError(t, store.Close())

	t.Run("down keeps the tasks", func(t *testing.T) {
		migrateTo(t, path, migrationAddDescription)
		db, err := sql.Open("sqlite", path)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		var n int
		require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks").Scan(&n))
		assert.Equal(t, 2, n)
		migrateTo(t, path, migrationAddStarted)
	})

	t.Run("started_by only takes known actors", func(t *testing.T) {
		db, err := sql.Open("sqlite", path)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		_, err = db.ExecContext(ctx, "UPDATE tasks SET started_by = 'robot' WHERE short_id = 1")
		assert.Error(t, err)
	})
}
