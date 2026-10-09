-- 合成数据查询基线；只写连接内临时表，结束后回滚，不访问实际资料库内容。
-- psql -v ON_ERROR_STOP=1 -v node_count=100000 -v tag_count=10000 -f tools/benchmark_tag_search.sql
\set ON_ERROR_STOP on
\if :{?node_count}
\else
\set node_count 100000
\endif
\if :{?tag_count}
\else
\set tag_count 10000
\endif
BEGIN;
CREATE TEMP TABLE bench_tags(id bigint PRIMARY KEY,library_id bigint,normalized_name text,deleted_at timestamptz) ON COMMIT DROP;
CREATE INDEX ON bench_tags(library_id,id) WHERE deleted_at IS NULL;
CREATE INDEX ON bench_tags USING gin(normalized_name gin_trgm_ops) WHERE deleted_at IS NULL;
INSERT INTO bench_tags SELECT n,3,CASE WHEN n%100=0 THEN '日语-' ELSE '标签-' END||lpad(n::text,8,'0'),NULL
  FROM generate_series(1,:tag_count) n;
CREATE TEMP TABLE bench_nodes(id bigint PRIMARY KEY,library_id bigint,name text,deleted_at timestamptz) ON COMMIT DROP;
CREATE INDEX ON bench_nodes(library_id,id) WHERE deleted_at IS NULL;
INSERT INTO bench_nodes SELECT n,3,'resource-'||n,NULL FROM generate_series(1,:node_count) n;
CREATE TEMP TABLE bench_rel(library_id bigint,tag_id bigint,node_id bigint,PRIMARY KEY(node_id,tag_id)) ON COMMIT DROP;
CREATE INDEX ON bench_rel(library_id,tag_id,node_id);
CREATE INDEX ON bench_rel(library_id,node_id);
-- 90% 热门标签、50% 次热门标签，以及三个分散标签，共约 4.4 个关系/资源。
INSERT INTO bench_rel SELECT 3,1,n FROM generate_series(1,:node_count) n WHERE n%10<>0;
INSERT INTO bench_rel SELECT 3,2,n FROM generate_series(1,:node_count) n WHERE n%2=0;
INSERT INTO bench_rel SELECT 3,3+n%(:tag_count-3),n FROM generate_series(1,:node_count) n;
INSERT INTO bench_rel SELECT 3,3+(n+997)%(:tag_count-3),n FROM generate_series(1,:node_count) n;
INSERT INTO bench_rel SELECT 3,3+(n+1999)%(:tag_count-3),n FROM generate_series(1,:node_count) n;
ANALYZE bench_tags;
ANALYZE bench_nodes;
ANALYZE bench_rel;
SELECT 'fixture' AS case_name,:node_count AS nodes,:tag_count AS tags,count(*) AS relations FROM bench_rel;

\echo tag_name_short_substring
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_tags
  WHERE library_id=3 AND deleted_at IS NULL AND normalized_name ILIKE '%日语%' AND id>0 ORDER BY id LIMIT 51;
\echo resource_popular_any
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_nodes
  WHERE library_id=3 AND deleted_at IS NULL AND id>0
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id IN(1) GROUP BY node_id)
  ORDER BY id LIMIT 51;
\echo resource_rare_any
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_nodes
  WHERE library_id=3 AND deleted_at IS NULL AND id>0
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id IN(7919) GROUP BY node_id)
  ORDER BY id LIMIT 51;
\echo resource_popular_all
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_nodes
  WHERE library_id=3 AND deleted_at IS NULL AND id>0
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id IN(1,2) GROUP BY node_id HAVING count(DISTINCT tag_id)=2)
  ORDER BY id LIMIT 51;
\echo resource_mixed_all
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_nodes
  WHERE library_id=3 AND deleted_at IS NULL AND id>0
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id IN(1,7919) GROUP BY node_id HAVING count(DISTINCT tag_id)=2)
  ORDER BY id LIMIT 51;
\echo resource_deep_page_any
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_nodes
  WHERE library_id=3 AND deleted_at IS NULL AND id > (:node_count*9/10)
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id IN(1) GROUP BY node_id)
  ORDER BY id LIMIT 51;
\echo optimized_popular_any
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_nodes
  WHERE library_id=3 AND deleted_at IS NULL AND id>0
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id IN(1) AND node_id>0)
  ORDER BY id LIMIT 51;
\echo optimized_rare_any
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_nodes
  WHERE library_id=3 AND deleted_at IS NULL AND id>0
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id IN(7919) AND node_id>0)
  ORDER BY id LIMIT 51;
\echo optimized_popular_all
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_nodes
  WHERE library_id=3 AND deleted_at IS NULL AND id>0
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id=1 AND node_id>0)
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id=2 AND node_id>0)
  ORDER BY id LIMIT 51;
\echo optimized_mixed_all
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_nodes
  WHERE library_id=3 AND deleted_at IS NULL AND id>0
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id=1 AND node_id>0)
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id=7919 AND node_id>0)
  ORDER BY id LIMIT 51;
\echo optimized_deep_page_any
EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) SELECT id FROM bench_nodes
  WHERE library_id=3 AND deleted_at IS NULL AND id>(:node_count*9/10)
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id IN(1) AND node_id>(:node_count*9/10))
  ORDER BY id LIMIT 51;
-- 比较完整交集，确保查询改写保留 ALL 语义，而不只是恰好第一页相同。
DO $$
DECLARE original bigint[]; optimized bigint[];
BEGIN
  SELECT array_agg(node_id ORDER BY node_id) INTO original FROM
    (SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id IN(1,7919) GROUP BY node_id HAVING count(DISTINCT tag_id)=2) matched;
  SELECT array_agg(id ORDER BY id) INTO optimized FROM bench_nodes WHERE library_id=3 AND deleted_at IS NULL
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id=1)
    AND id IN(SELECT node_id FROM bench_rel WHERE library_id=3 AND tag_id=7919);
  IF original IS DISTINCT FROM optimized THEN RAISE EXCEPTION 'tag intersection changed'; END IF;
END $$;
ROLLBACK;
