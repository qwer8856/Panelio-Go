package main

import (
	"context"
	"time"
)

type driveBreadcrumb struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Parent metadata is optional: a shared folder can be readable while its parent is not.
func (d *driveClient) browserBreadcrumbs(ctx context.Context, folder, root driveFile) []driveBreadcrumb {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	trail := []driveBreadcrumb{{ID: folder.ID, Name: folder.Name}}
	seen := map[string]bool{folder.ID: true}
	for folder.ID != root.ID && len(folder.Parents) > 0 && len(trail) < 32 {
		parent := folder.Parents[0]
		if seen[parent] {
			break
		}
		var err error
		if parent == root.ID {
			folder = root
		} else {
			folder, err = d.folderInfo(ctx, parent)
			if err != nil {
				break
			}
		}
		seen[folder.ID] = true
		trail = append(trail, driveBreadcrumb{ID: folder.ID, Name: folder.Name})
	}
	for left, right := 0, len(trail)-1; left < right; left, right = left+1, right-1 {
		trail[left], trail[right] = trail[right], trail[left]
	}
	return trail
}
