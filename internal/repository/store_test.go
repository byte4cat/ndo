package repository_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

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
