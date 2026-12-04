package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/fulmenhq/gofulmen/foundry"

	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// rootFlagHelp is the --root help shared by doctor, plan and replay.
const rootFlagHelp = "the directory target paths and seeds resolve against (default: the project file's directory); fuzzmuster does not check that its tree is the plan's revision"

// rootLong is the paragraph doctor, plan and replay add to their help.
const rootLong = `Target paths and seeds resolve against the project file's directory, or
--root when the file is kept outside the tree. Seeds must then be in that
tree too. fuzzmuster does not check that the tree at the root is the
revision a plan records.`

// projectRoot returns the directory target paths and seeds resolve
// against: --root when given, otherwise the project file's directory.
func projectRoot(cmd *cobra.Command, root, projectPath string) (dir string, given bool, err error) {
	if !cmd.Flags().Changed("root") {
		return filepath.Dir(projectPath), false, nil
	}
	if root == "" {
		return "", true, &UsageError{errors.New("--root was given an empty value")}
	}
	info, err := os.Stat(root)
	switch {
	case err != nil:
		return "", true, &InputError{foundry.ExitDirectoryNotFound, fmt.Errorf("--root %s: %s", quoted(root), reason(err))}
	case !info.IsDir():
		return "", true, &InputError{foundry.ExitDirectoryNotFound, fmt.Errorf("--root %s is not a directory", quoted(root))}
	}
	return root, true, nil
}

// withRootHint adds a pointer to --root to a missing seed refusal when
// --root was not given and the project file's directory holds none of the
// target paths: the file is most likely kept outside the tree.
func withRootHint(err error, dir string, given bool, p *project.Project) error {
	var ie *InputError
	if given || p == nil || !errors.As(err, &ie) || ie.Code != foundry.ExitDirectoryNotFound {
		return err
	}
	for _, t := range p.Targets {
		if info, statErr := os.Stat(filepath.Join(dir, filepath.FromSlash(t.Path))); statErr == nil && info.IsDir() {
			return err
		}
	}
	return &InputError{ie.Code, fmt.Errorf("%w; the project file's directory %s holds none of the target paths: if the file is kept outside the tree, pass --root with the tree's directory", ie.Err, quoted(dir))}
}
