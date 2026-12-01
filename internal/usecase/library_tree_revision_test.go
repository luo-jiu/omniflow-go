package usecase

import (
	"errors"
	"testing"

	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainlibrary "omniflow-go/internal/domain/library"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestLibraryTreeRevision(t *testing.T) {
	u, mock := newLibraryAccessLockFixture(t)
	owner := actor.Actor{Kind: actor.KindUser, ID: "42"}
	rows := func() *sqlmock.Rows { return sqlmock.NewRows([]string{"tree_revision", "label_revision"}) }
	for _, test := range []struct {
		name string
		rows *sqlmock.Rows
		want domainlibrary.TreeRevision
	}{
		{"untouched", rows(), domainlibrary.TreeRevision{}},
		{"changed", rows().AddRow(31, 17), domainlibrary.TreeRevision{TreeRevision: 31, LabelRevision: 17}},
	} {
		t.Run(test.name, func(t *testing.T) {
			expectLibraryAccessPolicy(mock, nil, 0)
			mock.ExpectQuery(`SELECT .* FROM "library_tree_revisions" WHERE .*`).
				WithArgs(int64(7)).WillReturnRows(test.rows)
			got, err := u.TreeRevision(t.Context(), owner, 7)
			if err != nil || got != test.want {
				t.Fatalf("TreeRevision = %+v, %v; want %+v", got, err, test.want)
			}
		})
	}

	expectLibraryAccessPolicy(mock, []byte("protected"), 1)
	if _, err := u.TreeRevision(t.Context(), owner, 7); !errors.Is(err, authz.ErrLibraryLocked) {
		t.Fatalf("locked library: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
