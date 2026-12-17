package cmd

import (
	"github.com/spf13/cobra"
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
			Args: cobra.ExactArgs(1),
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
