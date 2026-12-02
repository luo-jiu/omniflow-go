package usecase

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	ormlog "gorm.io/gorm/logger"
	"omniflow-go/internal/actor"
	"omniflow-go/internal/authz"
	domainlibrary "omniflow-go/internal/domain/library"
	"omniflow-go/internal/repository"
)

func TestCrossMoveRequiresTwoCurrentWriteGrants(t *testing.T) {
	u, mock, _ := newCopyTest(t)
	grants := authz.NewLibraryUnlocks()
	policies := copyLibraryPolicies{}
	var tokens []string
	for _, id := range []uint64{3, 4} {
		policies[id] = domainlibrary.AccessLockPolicy{OwnerID: 42, Version: 2, PublicKey: []byte{1}}
		token, _, err := grants.IssueGrant(authz.LibraryUnlockScope{OwnerID: 42, LibraryID: id, Version: 2})
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, token)
	}
	u.authorizer = authz.NewLibraryAuthorizerWithAccessLocks(policies, grants)
	cmd := MoveNodeBatchCommand{Actor: actor.Actor{Kind: actor.KindUser, ID: "42"}, LibraryID: 3, TargetLibraryID: 4, NewParentID: 91, Items: []MoveNodeBatchItemCommand{{NodeID: 11}}}
	for _, dry := range []bool{true, false} {
		cmd.DryRun = dry
		for _, token := range []string{"", tokens[0], tokens[1]} {
			if _, err := u.MoveBatch(authz.WithLibraryUnlockProof(context.Background(), token), cmd); !errors.Is(err, authz.ErrLibraryLocked) {
				t.Fatalf("missing grant: %v", err)
			}
		}
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM .*libraries.*FOR UPDATE").WithArgs(3, 4).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(3))
	mock.ExpectRollback()
	if _, err := u.MoveBatch(authz.WithLibraryUnlockProof(context.Background(), strings.Join(tokens, ",")), cmd); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 使用独立的完整 schema 副本覆盖延迟约束、两个库的变更触发器及预演回滚。
func TestCrossMoveWithPostgres(t *testing.T) {
	dsn := os.Getenv("OMNIFLOW_MOVE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable omniflow_move_test database with the project schema")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: ormlog.Default.LogMode(ormlog.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	var name string
	if err = db.Raw("SELECT current_database()").Scan(&name).Error; err != nil || name != "omniflow_move_test" {
		t.Fatal("requires dedicated omniflow_move_test database")
	}
	for _, tc := range []struct {
		name, setup string
		failure     bool
	}{
		{"preserves subtree, object and labels", "", false},
		{"large archive", "INSERT INTO nodes(id,library_id,parent_id,node_type,name) OVERRIDING SYSTEM VALUE SELECT 2000+i,3,1100,1,'page-'||i FROM generate_series(1,2500) AS i; INSERT INTO storage_objects(id,library_id,provider,bucket,object_key) OVERRIDING SYSTEM VALUE SELECT 2000+i,3,'offline','old','page/'||i FROM generate_series(1,2500) AS i; INSERT INTO node_files(file_id,library_id,storage_object_id) SELECT 2000+i,3,2000+i FROM generate_series(1,2500) AS i", false},
		{"same name", "INSERT INTO nodes(id,library_id,parent_id,node_type,name) OVERRIDING SYSTEM VALUE VALUES (1500,4,40,0,'album')", true},
		{"shared object", "INSERT INTO nodes(id,library_id,parent_id,node_type,name) OVERRIDING SYSTEM VALUE VALUES (1500,3,30,1,'elsewhere'); INSERT INTO node_files(file_id,library_id,storage_object_id) VALUES(1500,3,601)", true},
		{"external cover", "UPDATE nodes SET view_meta='{\"coverNodeId\":1101}' WHERE id=30", true},
		{"legacy tag projection", `UPDATE nodes SET view_meta='{"tagIds":[999999]}' WHERE id=1101`, true},
		{"active upload", `INSERT INTO upload_sessions(id,library_id,parent_id,actor_id,storage_key,file_name,file_size,content_type,storage_provider,mode,part_size,strict_parent,expires_at) VALUES ('test-upload',3,1100,'test','key','pending',2,'text/plain','offline','single',2,true,now()+interval '1 hour')`, true},
		{"conflicting label", "UPDATE tags SET color='#ffffff' WHERE id=802", true},
		{"recycled child", "UPDATE nodes SET deleted_at=now() WHERE id=1101", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := db.Begin()
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			defer tx.Rollback()
			exec := func(s string) {
				t.Helper()
				if err := tx.Exec(s).Error; err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO tag_target_kinds(key,label,resource_kind) SELECT key,key,key FROM unnest(ARRAY['folder','file','archive_root','audio_album']) k(key) ON CONFLICT DO NOTHING`)
			exec(`INSERT INTO libraries(id,name) OVERRIDING SYSTEM VALUE VALUES(3,'src'),(4,'dst')`)
			exec(`INSERT INTO nodes(id,library_id,parent_id,node_type,name,built_in_type,archive_mode,view_meta) OVERRIDING SYSTEM VALUE VALUES
   (30,3,NULL,0,'root','DEF',false,'{}'),(40,4,NULL,0,'root','DEF',false,'{}'),
   (1100,3,30,0,'album','AUDIO',true,'{"coverNodeId":1101,"extra":7}'),
   (1101,3,1100,1,'image','DEF',false,'{"tagIds":[701],"resume":3}')`)
			exec(`INSERT INTO storage_objects(id,library_id,provider,bucket,object_key) OVERRIDING SYSTEM VALUE VALUES(601,3,'offline','old','libraries/3/unchanged')`)
			exec(`INSERT INTO node_files(file_id,library_id,storage_object_id,mime_type) VALUES(1101,3,601,'image/png')`)
			exec(`INSERT INTO tags(id,name,library_id,usage,dimension,preset_key,color) OVERRIDING SYSTEM VALUE VALUES
   (701,'settings',3,'content','custom',NULL,'#123456'),(702,'red',3,'file_label','custom','red','#aa0000'),(802,'red',4,'file_label','custom','red','#aa0000')`)
			exec(`INSERT INTO node_tag_rel(node_id,tag_id,library_id) VALUES(1101,701,3),(1100,702,3)`)
			if tc.setup != "" {
				for _, q := range strings.Split(tc.setup, ";") {
					exec(q)
				}
			}
			exec("SET CONSTRAINTS ALL IMMEDIATE")
			exec("SET CONSTRAINTS ALL DEFERRED")
			u := NewNodeUseCase(repository.NewNodeRepository(tx), repository.NewTransactor(tx), nil, nil, nil)
			cmd := MoveNodeBatchCommand{LibraryID: 3, TargetLibraryID: 4, NewParentID: 40, Items: []MoveNodeBatchItemCommand{{NodeID: 1100}, {NodeID: 1101}}}
			scalar := func(q string) int64 {
				t.Helper()
				var n int64
				if err := tx.Raw(q).Scan(&n).Error; err != nil {
					t.Fatal(err)
				}
				return n
			}
			rev := func() int64 {
				return scalar("SELECT sum(tree_revision+label_revision) FROM library_tree_revisions WHERE library_id IN (3,4)")
			}
			before := rev()
			expectedSize := scalar("SELECT count(*) FROM nodes WHERE id=1100 OR parent_id=1100")

			for _, dry := range []bool{true, false} {
				cmd.DryRun = dry
				got, err := u.MoveBatch(context.Background(), cmd)
				if tc.failure {
					if !errors.Is(err, ErrConflict) {
						t.Fatalf("expected conflict: %v", err)
					}
				} else if err != nil || !slices.Equal(got.MovedNodeIDs, []uint64{1100}) || int64(len(got.TransferredNodeIDs)) != expectedSize {
					t.Fatalf("move: %+v %v", got, err)
				}
				if dry || tc.failure {
					if rev() != before || scalar("SELECT library_id FROM nodes WHERE id=1100") != 3 || scalar("SELECT library_id FROM storage_objects WHERE id=601") != 3 || scalar("SELECT count(*) FROM tags WHERE library_id=4") != 1 {
						t.Fatal("partial changes after dry-run or rejected move")
					}
					continue
				}
				if tc.name == "large archive" && scalar("SELECT count(*) FROM node_files f JOIN storage_objects s ON f.storage_object_id=s.id WHERE f.library_id=4 AND s.library_id=4 AND s.object_key LIKE 'page/%'") != 2500 {
					t.Fatal("archive incomplete")
				}
				if rev() <= before || scalar("SELECT count(*) FROM nodes WHERE (id=1100 AND parent_id=40 AND library_id=4 AND built_in_type='AUDIO' AND archive_mode AND view_meta->>'extra'='7') OR (id=1101 AND parent_id=1100 AND library_id=4 AND view_meta->>'resume'='3')") != 2 || scalar("SELECT count(*) FROM node_files f JOIN storage_objects s ON f.storage_object_id=s.id WHERE f.file_id=1101 AND f.library_id=4 AND s.library_id=4 AND s.object_key='libraries/3/unchanged' AND s.id=601") != 1 {
					t.Fatal("identity, metadata, bytes location or tree revisions not preserved")
				}
				if scalar("SELECT count(*) FROM node_tag_rel r JOIN tags t ON r.tag_id=t.id JOIN nodes n ON n.id=r.node_id WHERE r.library_id=4 AND t.library_id=4 AND ((t.id=802 AND n.id=1100) OR (t.name='settings' AND n.view_meta->'tagIds'=jsonb_build_array(t.id)))") != 2 {
					t.Fatal("lost labels or stale compatibility projection")
				}
				// 来自旧窗口/封面预热的写入不能在移动后重新建立跨库引用。
				if wrote, coverErr := repository.NewNodeRepository(tx).UpdateNodeFields(context.Background(), 30, 3, map[string]any{"view_meta": `{"coverNodeId":1101}`}); coverErr != nil || wrote {
					t.Fatalf("stale cover write succeeded: %v %v", wrote, coverErr)
				}
				if _, err = u.MoveBatch(context.Background(), cmd); !errors.Is(err, ErrNotFound) {
					t.Fatalf("repeated source move: %v", err)
				}
			}
		})
	}
}
