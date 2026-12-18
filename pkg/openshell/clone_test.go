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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	dw "github.com/devfile/api/v2/pkg/apis/workspaces/v1alpha2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gitProject(name, url string) dw.Project {
	return dw.Project{
		Name: name,
		ProjectSource: dw.ProjectSource{
			Git: &dw.GitProjectSource{
				GitLikeProjectSource: dw.GitLikeProjectSource{
					Remotes: map[string]string{"origin": url},
				},
			},
		},
	}
}

func zipProject(name string) dw.Project {
	return dw.Project{
		Name: name,
		ProjectSource: dw.ProjectSource{
			Zip: &dw.ZipProjectSource{Location: "https://example.com/" + name + ".zip"},
		},
	}
}

// cloneCalls returns the clone_project lines of a wrapped command's script.
func cloneCalls(t *testing.T, wrapped []string) []string {
	t.Helper()
	require.GreaterOrEqual(t, len(wrapped), 4)
	var calls []string
	for _, line := range strings.Split(wrapped[2], "\n") {
		if strings.HasPrefix(line, "clone_project ") {
			calls = append(calls, line)
		}
	}
	return calls
}

func TestWithProjectCloneNoProjects(t *testing.T) {
	command := []string{"sleep", "infinity"}

	wrapped, skipped := WithProjectClone(command, nil)

	assert.Equal(t, command, wrapped, "the command should be returned unchanged")
	assert.Empty(t, skipped)
}

func TestWithProjectCloneOneProject(t *testing.T) {
	command := []string{"sleep", "infinity"}

	wrapped, skipped := WithProjectClone(command, []dw.Project{
		gitProject("web", "https://github.com/example/web.git"),
	})

	assert.Empty(t, skipped)
	require.Len(t, wrapped, 6)
	assert.Equal(t, []string{"sh", "-c"}, wrapped[:2])
	assert.Equal(t, "--", wrapped[3])
	assert.Equal(t, command, wrapped[4:], "the original command should follow as arguments")
	assert.True(t, strings.HasSuffix(wrapped[2], "exec \"$@\"\n"), "the script should end by running the original command")
	assert.Equal(t, []string{
		`clone_project '/sandbox/web' 'https://github.com/example/web.git' 'origin' ''`,
	}, cloneCalls(t, wrapped))
	assert.Equal(t, []string{"sleep", "infinity"}, command, "the input should not be modified")
}

func TestWithProjectCloneSeveralProjects(t *testing.T) {
	withClonePath := gitProject("api", "https://github.com/example/api.git")
	withClonePath.ClonePath = "services/api"

	wrapped, skipped := WithProjectClone([]string{"sleep", "infinity"}, []dw.Project{
		gitProject("web", "https://github.com/example/web.git"),
		withClonePath,
		gitProject("docs", "https://github.com/example/docs.git"),
	})

	assert.Empty(t, skipped)
	assert.Equal(t, []string{
		`clone_project '/sandbox/web' 'https://github.com/example/web.git' 'origin' ''`,
		`clone_project '/sandbox/services/api' 'https://github.com/example/api.git' 'origin' ''`,
		`clone_project '/sandbox/docs' 'https://github.com/example/docs.git' 'origin' ''`,
	}, cloneCalls(t, wrapped), "projects should be cloned in devfile order, into their clone path")
}

func TestWithProjectCloneRevisionAndRemote(t *testing.T) {
	project := gitProject("web", "https://github.com/example/web.git")
	project.Git.Remotes["upstream"] = "https://github.com/upstream/web.git"
	project.Git.CheckoutFrom = &dw.CheckoutFrom{Remote: "upstream", Revision: "release-1.2"}

	singleRemote := gitProject("api", "https://github.com/example/api.git")
	singleRemote.Git.CheckoutFrom = &dw.CheckoutFrom{Revision: "v2.0.0"}

	wrapped, skipped := WithProjectClone([]string{"sleep", "infinity"}, []dw.Project{project, singleRemote})

	assert.Empty(t, skipped)
	assert.Equal(t, []string{
		`clone_project '/sandbox/web' 'https://github.com/upstream/web.git' 'upstream' 'release-1.2'`,
		`clone_project '/sandbox/api' 'https://github.com/example/api.git' 'origin' 'v2.0.0'`,
	}, cloneCalls(t, wrapped))
}

func TestWithProjectCloneSkipsWhatCannotBeCloned(t *testing.T) {
	ambiguous := gitProject("ambiguous", "https://github.com/example/a.git")
	ambiguous.Git.Remotes["upstream"] = "https://github.com/upstream/a.git"

	missingRemote := gitProject("missing-remote", "https://github.com/example/b.git")
	missingRemote.Git.CheckoutFrom = &dw.CheckoutFrom{Remote: "upstream"}

	outside := gitProject("outside", "https://github.com/example/c.git")
	outside.ClonePath = "../etc"

	custom := dw.Project{Name: "custom", ProjectSource: dw.ProjectSource{Custom: &dw.CustomProjectSource{ProjectSourceClass: "x"}}}

	wrapped, skipped := WithProjectClone([]string{"sleep", "infinity"}, []dw.Project{
		zipProject("archive"),
		gitProject("web", "https://github.com/example/web.git"),
		outside,
		ambiguous,
		missingRemote,
		custom,
	})

	assert.Equal(t, []string{
		`project "ambiguous": checkoutFrom has to name a remote when a project defines multiple remotes`,
		`project "archive": zip projects are not supported by the openshell workload kind`,
		`project "custom": custom projects are not supported by the openshell workload kind`,
		`project "missing-remote": checkoutFrom refers to non-existing remote upstream`,
		`project "outside": clone path "../etc" is not inside /sandbox`,
	}, skipped, "skipped projects should be sorted")
	assert.Equal(t, []string{
		`clone_project '/sandbox/web' 'https://github.com/example/web.git' 'origin' ''`,
	}, cloneCalls(t, wrapped), "the git project should still be cloned")
}

func TestWithProjectCloneOnlyZipProjects(t *testing.T) {
	command := []string{"sleep", "infinity"}

	wrapped, skipped := WithProjectClone(command, []dw.Project{zipProject("archive")})

	assert.Equal(t, command, wrapped, "the command should not be wrapped when nothing can be cloned")
	assert.Equal(t, []string{`project "archive": zip projects are not supported by the openshell workload kind`}, skipped)
}

func TestWithProjectCloneEmptyCommand(t *testing.T) {
	for _, command := range [][]string{nil, {}} {
		wrapped, skipped := WithProjectClone(command, []dw.Project{
			gitProject("web", "https://github.com/example/web.git"),
			zipProject("archive"),
		})

		assert.Empty(t, wrapped, "an empty command should not be wrapped: the image's entrypoint is not known")
		assert.Equal(t, []string{
			`project "archive": the container has no command to run after cloning`,
			`project "web": the container has no command to run after cloning`,
		}, skipped)
	}
}

func TestProjectSource(t *testing.T) {
	withClonePath := func(clonePath string) dw.Project {
		project := gitProject("app", "https://example.com/app.git")
		project.ClonePath = clonePath
		return project
	}
	noRemotes := gitProject("app", "")
	noRemotes.Git.Remotes = nil

	tests := []struct {
		name     string
		command  []string
		projects []dw.Project
		want     string
	}{
		{name: "no projects", want: "/sandbox"},
		{name: "one project", projects: []dw.Project{gitProject("app", "https://example.com/app.git")}, want: "/sandbox/app"},
		{
			name: "the first of several projects",
			projects: []dw.Project{
				gitProject("zeta", "https://example.com/zeta.git"),
				gitProject("alpha", "https://example.com/alpha.git"),
			},
			want: "/sandbox/zeta",
		},
		{name: "clone path", projects: []dw.Project{withClonePath("src/app")}, want: "/sandbox/src/app"},
		{name: "clone path outside the projects root", projects: []dw.Project{withClonePath("../etc")}, want: "/sandbox"},
		{
			name:     "first project that cannot be cloned",
			projects: []dw.Project{zipProject("archive"), gitProject("app", "https://example.com/app.git")},
			want:     "/sandbox",
		},
		{name: "project without remotes", projects: []dw.Project{noRemotes}, want: "/sandbox"},
		{
			name:     "nothing is cloned without a command",
			command:  []string{},
			projects: []dw.Project{gitProject("app", "https://example.com/app.git")},
			want:     "/sandbox",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			command := tt.command
			if command == nil {
				command = []string{"sleep", "infinity"}
			}
			assert.Equal(t, tt.want, ProjectSource(command, tt.projects))
		})
	}
}

func TestWithProjectCloneQuotesShellMetacharacters(t *testing.T) {
	project := gitProject("web", `https://example.com/repo.git'; touch injected; echo '$(touch injected) `+"`touch injected`")
	project.ClonePath = "my dir/$(touch injected)"
	project.Git.CheckoutFrom = &dw.CheckoutFrom{Revision: `main"; touch injected; "`}

	wrapped, skipped := WithProjectClone([]string{"echo", "$HOME; touch injected"}, []dw.Project{project})

	assert.Empty(t, skipped)
	assert.Equal(t, []string{
		`clone_project '/sandbox/my dir/$(touch injected)' ` +
			`'https://example.com/repo.git'\''; touch injected; echo '\''$(touch injected) ` + "`touch injected`' " +
			`'origin' 'main"; touch injected; "'`,
	}, cloneCalls(t, wrapped))
	assert.Equal(t, []string{"echo", "$HOME; touch injected"}, wrapped[4:], "the original command should be passed through untouched")
}

// TestWithProjectCloneScriptRuns runs the generated script with a stand-in for
// git, to check what the shell really does with it: every devfile value reaches
// git as exactly one argument, nothing in them is executed, a failed clone does
// not stop the command, and the original command runs with its arguments.
func TestWithProjectCloneScriptRuns(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not available")
	}

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	require.NoError(t, os.Mkdir(binDir, 0o755))
	gitLog := filepath.Join(dir, "git.log")
	// Records each argument on its own line, and fails for the "broken" repository.
	fakeGit := "#!/bin/sh\n" +
		"for arg in \"$@\"; do printf '%s\\n' \"$arg\" >> \"$GIT_LOG\"; done\n" +
		"printf '%s\\n' '--' >> \"$GIT_LOG\"\n" +
		"case \"$*\" in *broken*) exit 1;; esac\n"
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "git"), []byte(fakeGit), 0o755))

	hostile := gitProject("hostile", `https://example.com/repo.git'; touch injected; echo '$(touch injected)`)
	hostile.ClonePath = "my dir/$(touch injected)"
	hostile.Git.CheckoutFrom = &dw.CheckoutFrom{Revision: "main; touch injected"}

	wrapped, skipped := WithProjectClone([]string{"printf", "%s|", "ran", "$HOME; touch injected", ""}, []dw.Project{
		hostile,
		gitProject("broken", "https://example.com/broken.git"),
		gitProject("last", "https://example.com/last.git"),
	})
	require.Empty(t, skipped)
	require.Equal(t, "sh", wrapped[0])

	cmd := exec.Command(shell, wrapped[1:]...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"), "GIT_LOG=" + gitLog, "HOME=/home/user"}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	require.NoError(t, err, "the command should run even though a clone failed: %s", stderr.String())

	assert.Equal(t, "ran|$HOME; touch injected||", string(stdout), "the original command should run with its arguments unchanged")
	assert.Contains(t, stderr.String(), "Failed to clone https://example.com/broken.git into /sandbox/broken")
	assert.Contains(t, stderr.String(), "only repositories that can be read without credentials are supported")

	_, err = os.Stat(filepath.Join(dir, "injected"))
	assert.True(t, os.IsNotExist(err), "nothing from the devfile should be executed")

	recorded, err := os.ReadFile(gitLog)
	require.NoError(t, err)
	assert.Equal(t, strings.Join([]string{
		"clone", "--origin", "origin", "--", `https://example.com/repo.git'; touch injected; echo '$(touch injected)`, "/sandbox/my dir/$(touch injected)", "--",
		"-C", "/sandbox/my dir/$(touch injected)", "checkout", "main; touch injected", "--", "--",
		"clone", "--origin", "origin", "--", "https://example.com/broken.git", "/sandbox/broken", "--",
		"clone", "--origin", "origin", "--", "https://example.com/last.git", "/sandbox/last", "--",
	}, "\n")+"\n", string(recorded))
}

// TestWithProjectCloneScriptSkipsExistingTarget checks that a project whose
// target directory exists is not cloned again.
func TestWithProjectCloneScriptSkipsExistingTarget(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not available")
	}

	// The script only clones into SandboxProjectsRoot, which a test cannot
	// create, so the function is run against a temporary directory instead.
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing")
	require.NoError(t, os.Mkdir(existing, 0o755))
	binDir := filepath.Join(dir, "bin")
	require.NoError(t, os.Mkdir(binDir, 0o755))
	marker := filepath.Join(dir, "git-was-called")
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "git"), []byte("#!/bin/sh\ntouch \"$MARKER\"\n"), 0o755))

	script := cloneFunction + "clone_project " + shellQuote(existing) + " 'https://example.com/repo.git' 'origin' ''\n"
	cmd := exec.Command(shell, "-c", script)
	cmd.Env = []string{"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"), "MARKER=" + marker}
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))

	_, err = os.Stat(marker)
	assert.True(t, os.IsNotExist(err), "git should not be called for a target that exists")
}
