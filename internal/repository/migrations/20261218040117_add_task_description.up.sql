-- description is an optional longer body of a task (Markdown: background,
-- acceptance criteria, a checklist); NULL when the task has none.
ALTER TABLE tasks ADD COLUMN description TEXT;
