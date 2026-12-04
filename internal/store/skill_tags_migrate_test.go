package store

import (
	"slices"
	"testing"
)

func TestSkillTagsAndSourceMigration(t *testing.T) {
	pool := newSchemaPool(t)
	ctx := t.Context()
	migrations, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(migrations, func(m migration) bool { return m.Version == 39 })
	if index < 0 {
		t.Fatal("缺少迁移 039")
	}
	if _, err := migrate(ctx, pool, migrations[:index]); err != nil {
		t.Fatal(err)
	}
	var legacyID string
	if err := pool.QueryRow(ctx, `INSERT INTO skills (slug, title, description, instructions, skill_md, icon_key)
		VALUES ('legacy-skill', '历史技能', '升级前已存在', '核查逻辑', '# 历史技能', 'audit')
		RETURNING id::text`).Scan(&legacyID); err != nil {
		t.Fatal(err)
	}

	applied, err := migrate(ctx, pool, migrations[:index+1])
	if err != nil || len(applied) != 1 || applied[0].Version != 39 {
		t.Fatalf("应只应用迁移 039：%+v，%v", applied, err)
	}

	st := &Store{pool: pool}
	legacy, err := st.GetSkill(ctx, legacyID)
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy.Tags) != 0 || legacy.SourceRunID != nil {
		t.Fatalf("历史技能升级后应默认空标签且无来源运行：%+v", legacy)
	}

	// 验证 minisca_worker_role 已显式回收 skills / skill_files 写权限，保留只读查询能力。
	for _, table := range []string{"skills", "skill_files"} {
		for _, priv := range []string{"INSERT", "UPDATE", "DELETE"} {
			var allowed bool
			if err := pool.QueryRow(ctx, `SELECT has_table_privilege('minisca_worker_role', $1, $2)`, table, priv).Scan(&allowed); err != nil {
				t.Fatalf("检查 %s %s 权限失败：%v", table, priv, err)
			}
			if allowed {
				t.Fatalf("minisca_worker_role 不应具备 %s.%s 写权限", table, priv)
			}
		}
		var canSelect bool
		if err := pool.QueryRow(ctx, `SELECT has_table_privilege('minisca_worker_role', $1, 'SELECT')`, table).Scan(&canSelect); err != nil {
			t.Fatalf("检查 %s SELECT 权限失败：%v", table, err)
		}
		if !canSelect {
			t.Fatalf("minisca_worker_role 应保留 %s 只读权限", table)
		}
	}

	// 验证 tags 与 source_run_id 持久化，以及删除来源运行后 ON DELETE SET NULL。
	taskID := insertLegacyTask(t, pool, "来源运行会话")
	const digest = "sha256:skill-source-run-migration"
	markLegacyTaskReady(t, pool, taskID, t.TempDir(), digest)
	runID, err := st.StartReview(ctx, taskID, digest, "migration-test", "", "", RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	skillID, err := st.CreateSkill(ctx, Skill{
		Slug:         "go-authz-check",
		Title:        "Go 越权核查",
		Description:  "通用模板",
		Instructions: "核查鉴权",
		SkillMD:      "# Go 越权核查",
		IconKey:      "auth",
		Tags:         []string{"go", "gin", "authz"},
		SourceRunID:  &runID,
	})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := st.GetSkill(ctx, skillID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(loaded.Tags, []string{"go", "gin", "authz"}) || loaded.SourceRunID == nil || *loaded.SourceRunID != runID {
		t.Fatalf("技能标签与来源运行未正确保存：%+v", loaded)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM review_runs WHERE id = $1::uuid`, runID); err != nil {
		t.Fatal(err)
	}
	afterDelete, err := st.GetSkill(ctx, skillID)
	if err != nil {
		t.Fatal(err)
	}
	if afterDelete.SourceRunID != nil || !slices.Equal(afterDelete.Tags, []string{"go", "gin", "authz"}) {
		t.Fatalf("删除来源运行后 source_run_id 应置空且技能标签保留：%+v", afterDelete)
	}
}
