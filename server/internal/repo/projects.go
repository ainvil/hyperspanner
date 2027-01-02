package repo

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// projectsFolder holds a folder for each project.
const projectsFolder = "projects"

// ProjectFile is the file that makes a folder a project.
const ProjectFile = "project.json"

// What the server reads of the projects, all of which it sends to each app. A tree can name the same folder many times.
const (
	maxProjects     = 500
	maxProjectBytes = 16 << 10
)

// ProjectTrees returns the tree of each project's folder, by the project's name. The commit can be zero, and then has none.
func (r *Repo) ProjectTrees(commit Hash) (map[string]Hash, error) {
	folders, err := r.foldersBelow(commit, projectsFolder)
	trees := map[string]Hash{}
	for _, f := range folders {
		trees[f.name] = f.hash
	}
	return trees, err
}

// setupScript is the script that gets a machine ready for a project.
const setupScript = "setup"

// ErrProjectExists is for a new project with the name of one that the commit has.
var ErrProjectExists = errorf("there is already a project with this name")

// AddProject adds a commit to the repo that comes after the given one, and has one more project. Without a setup, the project has no such script.
// The given commit can be zero.
func (r *Repo) AddProject(commit Hash, name string, file, setup []byte) (Hash, error) {
	if !wire.ValidRepoFolder(name) {
		return Hash{}, errorf("the name of a project %s", folderNameRule)
	}
	trees, err := r.ProjectTrees(commit)
	if err != nil {
		return Hash{}, err
	}
	if _, ok := trees[name]; ok {
		return Hash{}, ErrProjectExists
	}
	files := []entry{{modeFile, ProjectFile, r.write(plumbing.BlobObject, file)}}
	if len(setup) > 0 {
		files = append(files, entry{modeProgram, setupScript, r.write(plumbing.BlobObject, setup)})
	}
	commit, err = r.setFolder(commit, projectsFolder, name, r.writeTree(files), "Add the project "+name)
	if err == nil && (r.bytes > maxUnpacked || len(r.objects) > maxObjects) {
		err = ErrTooLarge
	}
	return commit, err
}

// Projects returns the project.json of each project that the commit has, by the project's name. The commit can be zero, and then has none.
func (r *Repo) Projects(commit Hash) (map[string][]byte, error) {
	folders, err := r.foldersBelow(commit, projectsFolder)
	if err != nil {
		return nil, err
	}
	if len(folders) > maxProjects {
		return nil, errorf("the repo has more than %d projects", maxProjects)
	}
	files, visits := map[string][]byte{}, 0
	for _, f := range folders {
		path := projectsFolder + "/" + f.name
		if !wire.ValidRepoFolder(f.name) {
			return nil, errorf("the repo has a folder %q. The name of a project's folder %s", path, folderNameRule)
		}
		entries, err := r.tree(f.hash)
		if err != nil {
			return nil, err
		}
		if visits += len(entries); visits > maxVisits {
			return nil, errorf("the folders of the projects have more than %d files and folders", maxVisits)
		}
		at := slices.IndexFunc(entries, func(e entry) bool { return e.name == ProjectFile })
		if at < 0 {
			return nil, errorf("the folder %s has no %s", path, ProjectFile)
		}
		if m := entries[at].mode; m == modeFolder || m == modeLink || m == modeModule {
			return nil, errorf("%s/%s is not a file", path, ProjectFile)
		}
		text, err := r.content(entries[at].hash, plumbing.BlobObject)
		if err != nil {
			return nil, err
		}
		if len(text) > maxProjectBytes {
			return nil, errorf("%s/%s has more than %d KiB", path, ProjectFile, maxProjectBytes>>10)
		}
		files[f.name] = text
	}
	return files, nil
}

// Folders has the hashes of the folders that the scripts of projects depend on.
type Folders struct {
	Personal string            // of the folder personal/, or empty
	Projects map[string]string // by the project's name
	Shared   string            // one for all folders that projects can share
}

// Folders returns those of a commit whose projects are valid. The commit can be zero, and then has none.
func (r *Repo) Folders(commit Hash) (f Folders, err error) {
	f.Projects = map[string]string{}
	if commit.IsZero() {
		return f, nil
	}
	projects, err := r.foldersBelow(commit, projectsFolder)
	if err != nil {
		return f, err
	}
	for _, p := range projects {
		f.Projects[p.name] = p.hash.String()
	}
	root, _, err := r.commit(commit)
	if err != nil {
		return f, err
	}
	top, err := r.tree(root)
	if err != nil {
		return f, err
	}
	shared := sha256.New()
	for _, e := range top {
		switch {
		case e.mode != modeFolder || e.name == projectsFolder || e.name == pluginsFolder:
		case e.name == "personal":
			f.Personal = e.hash.String()
		default:
			fmt.Fprintf(shared, "%s %q\n", e.hash, e.name)
		}
	}
	f.Shared = fmt.Sprintf("%x", shared.Sum(nil))
	return f, nil
}
