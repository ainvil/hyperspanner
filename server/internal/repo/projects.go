package repo

import (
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
