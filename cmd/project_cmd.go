package cmd

import (
	"context"
	"strings"

	"github.com/spf13/cobra"

	"github.com/byte4cat/ndo/internal/usecase"
)

func newProjectsCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "projects",
		Short: "List every project and the inbox with their pending counts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			s, err := a.open(ctx)
			if err != nil {
				return err
			}
			list, err := s.Projects.List(ctx)
			if err != nil {
				return err
			}
			return a.printProjects(list)
		},
	}
}

func newProjectCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Change which project this checkout belongs to",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "relink <project-id>",
			Short: "Link this checkout to an existing project after its history was rewritten",
			Long: "Links this checkout to the project whose id starts with <project-id> (see `ndo projects`).\n" +
				"If this checkout already has its own project, its tasks are moved over and it is deleted.",
			Args:              cobra.ExactArgs(1),
			ValidArgsFunction: a.completeProjects,
			RunE: func(cmd *cobra.Command, args []string) error {
				ctx := cmd.Context()
				s, err := a.open(ctx)
				if err != nil {
					return err
				}
				dir, err := a.getwd()
				if err != nil {
					return err
				}
				result, err := s.Projects.Relink(ctx, dir, args[0])
				if err != nil {
					return err
				}
				if a.flags.json {
					v := relinkView{
						Project:        newProjectView(result.Project),
						MovedTasks:     result.MovedTasks,
						LinkedByConfig: result.LinkedByConfig,
					}
					if result.Merged.ID != "" {
						merged := newProjectView(result.Merged)
						v.MergedProject = &merged
					}
					return a.printJSON(v)
				}
				a.printf("this checkout now belongs to project %s (%s)\n", result.Project.ID.Short(), result.Project.Name())
				if result.LinkedByConfig {
					a.printf("linked through git config (ndo.project); no tasks were moved\n")
				}
				if result.Merged.ID != "" {
					a.printf("moved %d task(s) from project %s and deleted it\n", result.MovedTasks, result.Merged.ID.Short())
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "split",
			Short: "Make this checkout (a fork) a new, empty project of its own",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				ctx := cmd.Context()
				s, err := a.open(ctx)
				if err != nil {
					return err
				}
				dir, err := a.getwd()
				if err != nil {
					return err
				}
				project, err := s.Projects.Split(ctx, dir, a.deps.Now())
				if err != nil {
					return err
				}
				if a.flags.json {
					return a.printJSON(singleProjectView{Project: newProjectView(project)})
				}
				a.printf("this checkout is now project %s (%s), starting empty\n", project.ID.Short(), project.Name())
				return nil
			},
		},
	)
	return cmd
}

// completeProjects completes the project of `ndo project relink`, offering
// "<id>\t<name>  <path>" for every project.
func (a *app) completeProjects(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	list, err := a.projectCandidates(cmd.Context())
	if err != nil {
		// Completion must not print into the person's command line; on any
		// error (no database yet, a bad setting) it offers nothing.
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var completions []cobra.Completion
	for _, p := range list.Projects {
		id := string(p.Project.ID)
		if strings.HasPrefix(id, strings.ToLower(toComplete)) {
			completions = append(completions, cobra.CompletionWithDesc(id, p.Project.Name()+"  "+p.Project.Path))
		}
	}
	return completions, cobra.ShellCompDirectiveNoFileComp
}

func (a *app) projectCandidates(ctx context.Context) (usecase.ProjectList, error) {
	s, err := a.openReadOnly(ctx)
	if err != nil {
		return usecase.ProjectList{}, err
	}
	return s.Projects.List(ctx)
}
