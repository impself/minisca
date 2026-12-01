CREATE TABLE skill_versions (
    version_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    skill_id uuid NOT NULL,
    title text NOT NULL,
    skill_md text NOT NULL
);
CREATE INDEX skill_versions_current ON skill_versions (skill_id, version_id DESC);
CREATE TABLE skill_version_files (
    version_id bigint NOT NULL REFERENCES skill_versions,
    path text NOT NULL,
    content text NOT NULL,
    size_bytes integer NOT NULL,
    is_binary boolean NOT NULL,
    PRIMARY KEY (version_id, path)
);

-- 技能和附属文件由同一事务保存，提交时才复制完整内容。
CREATE FUNCTION record_skill_version() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    revision bigint;
BEGIN
    INSERT INTO skill_versions(skill_id, title, skill_md)
        VALUES (NEW.id, NEW.title, NEW.skill_md) RETURNING version_id INTO revision;
    INSERT INTO skill_version_files
        SELECT revision, path, content, size_bytes, is_binary FROM skill_files WHERE skill_id=NEW.id;
    RETURN NULL;
END
$$;
CREATE CONSTRAINT TRIGGER skill_saved AFTER INSERT OR UPDATE ON skills
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION record_skill_version();
UPDATE skills SET updated_at=updated_at;

-- 迁移前的运行没有版本记录，不能将当前文件当作当时的内容。
ALTER TABLE review_runs ADD COLUMN skill_version_ids bigint[] NOT NULL DEFAULT '{}';
REVOKE INSERT, UPDATE, DELETE ON skill_versions, skill_version_files FROM minisca_worker_role;
