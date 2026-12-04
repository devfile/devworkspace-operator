//
// Copyright (c) 2019-2026 Red Hat, Inc.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//

package openshell

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	dw "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha2"

	"github.com/devfile/devworkspace-operator/pkg/library/projects"
)

// cloneFunction is the shell function that clones one project. Its arguments
// are the target directory, the repository URL, the remote name and the
// revision, which may be empty. It never fails: the sandbox command has to run
// whether or not a project could be cloned.
//
// A target that already exists is left alone, so that restarting a stopped
// sandbox neither fails nor overwrites work.
const cloneFunction = `clone_project() {
  if [ -e "$1" ]; then
    return 0
  fi
  if ! git clone --origin "$3" -- "$2" "$1"; then
    echo "Failed to clone $2 into $1; only repositories that can be read without credentials are supported" >&2
    return 0
  fi
  if [ -n "$4" ] && ! git -C "$1" checkout "$4" --; then
    echo "Failed to check out revision $4 in $1" >&2
  fi
  return 0
}
`

// WithProjectClone returns a command that clones projects into SandboxProjectsRoot
// and then runs the original command. It returns command unchanged when there is
// nothing to clone. Skipped lists projects that cannot be cloned, sorted.
//
// The returned command is ["sh", "-c", script, "--", command...]. The script
// ends with exec "$@", so the original command replaces the shell and is passed
// through as arguments, never as script text. Values from the devfile appear in
// the script only as single-quoted words.
//
// Only git projects are cloned, with the remote, revision and clone path the
// project-clone container would use. No credentials are available, so only
// repositories that can be read without authentication are cloned; a clone
// that fails is reported on the sandbox's stderr and does not stop the command.
//
// When command is empty nothing is wrapped, because the image's entrypoint is
// not known, and every project is listed in skipped.
func WithProjectClone(command []string, devfileProjects []dw.Project) (wrapped []string, skipped []string) {
	var script strings.Builder
	cloned := 0
	for i := range devfileProjects {
		project := &devfileProjects[i]
		if len(command) == 0 {
			skipped = append(skipped, skippedProject(project, "the container has no command to run after cloning"))
			continue
		}
		call, err := cloneCall(project)
		if err != nil {
			skipped = append(skipped, skippedProject(project, err.Error()))
			continue
		}
		script.WriteString(call)
		cloned++
	}
	sort.Strings(skipped)

	if cloned == 0 {
		return command, skipped
	}

	wrapped = make([]string, 0, len(command)+4)
	wrapped = append(wrapped, "sh", "-c", cloneFunction+script.String()+`exec "$@"`+"\n", "--")
	wrapped = append(wrapped, command...)
	return wrapped, skipped
}

// ProjectSource returns the value of PROJECT_SOURCE for a sandbox whose command is
// wrapped by WithProjectClone: the directory the first project is cloned to, as
// in a Deployment-based workspace. It is SandboxProjectsRoot when there are no
// projects or the first one is not cloned, because its directory would not exist.
// Pass the command before it is wrapped.
func ProjectSource(command []string, devfileProjects []dw.Project) string {
	if len(command) == 0 || len(devfileProjects) == 0 {
		return SandboxProjectsRoot
	}
	if _, err := cloneCall(&devfileProjects[0]); err != nil {
		return SandboxProjectsRoot
	}
	return path.Join(SandboxProjectsRoot, projects.GetClonePath(&devfileProjects[0]))
}

func skippedProject(project *dw.Project, reason string) string {
	return fmt.Sprintf("project %q: %s", project.Name, reason)
}

// cloneCall returns the line of script that clones a project, or the reason it
// cannot be cloned.
func cloneCall(project *dw.Project) (string, error) {
	if project.Git == nil {
		switch {
		case project.Zip != nil:
			return "", errors.New("zip projects are not supported by the openshell workload kind")
		case project.Custom != nil:
			return "", errors.New("custom projects are not supported by the openshell workload kind")
		default:
			return "", errors.New("it has no git source")
		}
	}

	remoteName, remoteURL, err := defaultRemote(project.Git)
	if err != nil {
		return "", err
	}
	revision := ""
	if project.Git.CheckoutFrom != nil {
		revision = project.Git.CheckoutFrom.Revision
	}

	clonePath := projects.GetClonePath(project)
	target := path.Join(SandboxProjectsRoot, clonePath)
	if !strings.HasPrefix(target, SandboxProjectsRoot+"/") {
		return "", fmt.Errorf("clone path %q is not inside %s", clonePath, SandboxProjectsRoot)
	}

	words := []string{target, remoteURL, remoteName, revision}
	quoted := make([]string, 0, len(words))
	for _, word := range words {
		if strings.ContainsRune(word, 0) {
			return "", errors.New("it has a value that contains a NUL character")
		}
		quoted = append(quoted, shellQuote(word))
	}
	return "clone_project " + strings.Join(quoted, " ") + "\n", nil
}

// defaultRemote returns the remote a project is cloned from, by the rules the
// project-clone container follows.
func defaultRemote(git *dw.GitProjectSource) (name, url string, err error) {
	if len(git.Remotes) == 0 {
		return "", "", errors.New("it does not define remotes")
	}
	if git.CheckoutFrom != nil && git.CheckoutFrom.Remote != "" {
		name = git.CheckoutFrom.Remote
		url, ok := git.Remotes[name]
		if !ok {
			return "", "", fmt.Errorf("checkoutFrom refers to non-existing remote %s", name)
		}
		return name, url, nil
	}
	if len(git.Remotes) > 1 {
		return "", "", errors.New("checkoutFrom has to name a remote when a project defines multiple remotes")
	}
	for name, url := range git.Remotes {
		return name, url, nil
	}
	return "", "", errors.New("it does not define remotes")
}

// shellQuote returns s as one single-quoted word for a POSIX shell. Nothing is
// special inside single quotes, so the only character to handle is the single
// quote itself: the quoted word is closed, an escaped quote is written, and
// the quoted word is opened again.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
