// Package app shows how an application uses the generated code.
package app

import (
	"context"

	"github.com/ken-tunc/sqlopt/examples/postgres/db/gen"
)

// Viewer is the signed-in user.
type Viewer struct {
	ID    gen.UserID
	Admin bool
}

// Filter is what the user asked for.
type Filter struct {
	Title  string
	Folder *gen.FolderID
	Newest bool // recently added to the folder first
}

// Search returns the documents that the viewer may see. db is for the tenant of the
// viewer: the code that verifies who that is calls ForTenant.
func Search(ctx context.Context, db *gen.TenantDB, v Viewer, f Filter) ([]gen.Document, error) {
	q := db.SearchDocs(v.ID, 100)
	if v.Admin {
		q.Everyone()
	} else {
		q.Own()
		q.OrgWide()
		q.Shared()
	}
	if f.Title != "" {
		q.TitleLike("%" + f.Title + "%")
	}
	if f.Folder != nil {
		in := q.InFolder(*f.Folder)
		if f.Newest {
			q.OrderBy(in.Sort.AddedAt.Desc())
		}
	}
	if f.Title == "" && f.Folder == nil {
		q.Everything() // else a filter that is forgotten above is an error
	}
	if f.Title == "" && f.Folder == nil {
		q.Everything() // else a filter that is forgotten above is an error
	}
	q.OrderBy(q.Sort.Title.Asc())
	return q.All(ctx)
}
