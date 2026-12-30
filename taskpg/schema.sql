-- Run as the dedicated migration owner, never as an app login.
BEGIN;
CREATE SCHEMA IF NOT EXISTS forge_tasks;
REVOKE ALL ON SCHEMA forge_tasks FROM PUBLIC;
SET LOCAL search_path = pg_catalog, forge_tasks, pg_temp;

CREATE TABLE IF NOT EXISTS forge_tasks.dataset (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 authority uuid NOT NULL DEFAULT gen_random_uuid()
);
INSERT INTO forge_tasks.dataset DEFAULT VALUES ON CONFLICT DO NOTHING;

-- One login has one role per project. NULL worker_id means panel editor.
-- Membership is provisioned by the owner, independently of registration.
CREATE TABLE IF NOT EXISTS forge_tasks.bindings (
 login name NOT NULL, project text NOT NULL,
 worker_id text CHECK (worker_id ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'),
 PRIMARY KEY(login,project)
);
CREATE TABLE IF NOT EXISTS forge_tasks.projects (
 id text PRIMARY KEY, root text NOT NULL, seq bigint NOT NULL DEFAULT 0,
 cards jsonb NOT NULL DEFAULT '{}'
);
CREATE TABLE IF NOT EXISTS forge_tasks.changes (
 project text REFERENCES forge_tasks.projects, seq bigint, event jsonb NOT NULL,
 PRIMARY KEY(project,seq)
);
CREATE TABLE IF NOT EXISTS forge_tasks.intents (
 login name, actor text, key text, request jsonb NOT NULL, result jsonb NOT NULL,
 PRIMARY KEY(login,actor,key)
);
CREATE TABLE IF NOT EXISTS forge_tasks.attempts (
 id text PRIMARY KEY, project text NOT NULL, task text NOT NULL,
 generation bigint NOT NULL, admission jsonb NOT NULL, outcome jsonb,
 UNIQUE(project,task,generation)
);

-- No direct app access, even if a table grant is added accidentally.
ALTER TABLE forge_tasks.dataset ENABLE ROW LEVEL SECURITY;
ALTER TABLE forge_tasks.bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE forge_tasks.projects ENABLE ROW LEVEL SECURITY;
ALTER TABLE forge_tasks.changes ENABLE ROW LEVEL SECURITY;
ALTER TABLE forge_tasks.intents ENABLE ROW LEVEL SECURITY;
ALTER TABLE forge_tasks.attempts ENABLE ROW LEVEL SECURITY;

CREATE OR REPLACE FUNCTION forge_tasks.read(op text, arg jsonb) RETURNS jsonb
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, forge_tasks, pg_temp AS $$
DECLARE
 p text := arg->>'project'; k text := arg->>'task';
 machine text; proj projects; a attempts; result jsonb; receipt intents;
BEGIN
 IF arg ? 'authority' AND arg->>'authority' IS DISTINCT FROM (SELECT authority::text FROM dataset)
 THEN RAISE SQLSTATE 'P1008'; END IF;
 IF op='authority' THEN
   RETURN (SELECT to_jsonb(authority) FROM dataset);
 ELSIF op='projects' THEN
   RETURN (SELECT coalesce(jsonb_agg(jsonb_build_object('ProjectID',id,'Name',id) ||
       CASE WHEN arg->>'activity'='true' THEN jsonb_build_object('LastActivityAt',coalesce(
         (SELECT (c.event->>'At')::timestamptz FROM changes c WHERE c.project=projects.id AND c.seq=projects.seq),
         (SELECT max((v #>> '{Workspace,updatedAt}')::timestamptz) FROM jsonb_each(projects.cards) AS entry(key,v))
       )) ELSE '{}'::jsonb END ORDER BY id COLLATE "C"),'[]')
     FROM projects WHERE session_user=current_user OR EXISTS
      (SELECT FROM bindings WHERE login=session_user AND project=id));
 END IF;
 SELECT worker_id INTO machine FROM bindings WHERE login=session_user AND project=p;
 IF NOT FOUND AND session_user<>current_user THEN RAISE SQLSTATE 'P1001'; END IF;
 IF op='workspace-receipt' THEN
   IF machine IS NOT NULL AND session_user<>current_user THEN RAISE SQLSTATE 'P1004'; END IF;
   SELECT * INTO receipt FROM intents
     WHERE login=session_user AND actor=arg->>'actor' AND key=arg->>'intent';
   IF NOT FOUND THEN RAISE SQLSTATE 'P1001'; END IF;
   IF receipt.request IS DISTINCT FROM jsonb_build_array(
       CASE WHEN k IS NULL THEN 'create-full' ELSE 'amend' END,arg-'actor'-'intent')
   THEN RAISE SQLSTATE 'P1005'; END IF;
   RETURN receipt.result;
 END IF;
 SELECT * INTO proj FROM projects WHERE id=p;
 IF NOT FOUND THEN RAISE SQLSTATE 'P1001'; END IF;
 CASE op
 WHEN 'get' THEN
   IF NOT (proj.cards ? k) THEN RAISE SQLSTATE 'P1001'; END IF;
   RETURN proj.cards->k;
 WHEN 'list' THEN
   RETURN jsonb_build_object('Seq',proj.seq,'Cards',proj.cards);
 WHEN 'watch' THEN
   IF (arg->>'after')::bigint NOT BETWEEN 0 AND proj.seq THEN RAISE SQLSTATE 'P1002'; END IF;
   RETURN (SELECT event FROM changes WHERE project=p AND seq=(arg->>'after')::bigint+1);
 WHEN 'interrupted-outcome' THEN
   SELECT * INTO a FROM attempts WHERE id=arg->'claim'->>'AttemptID' AND project=p AND task=k;
   IF NOT FOUND OR (session_user<>current_user AND machine IS DISTINCT FROM a.admission->>'WorkerID') OR
      a.admission-'ValidUntil'-'Fence' IS DISTINCT FROM arg->'claim' OR
      coalesce(a.admission->>'Fence','')='' OR a.admission->>'Fence' IS DISTINCT FROM arg->>'fence' OR
      (a.admission->>'ValidUntil')::timestamptz IS NULL OR
      NOT isfinite((a.admission->>'ValidUntil')::timestamptz) OR
      (a.admission->>'ValidUntil')::timestamptz='0001-01-01 00:00:00+00' OR
      (a.admission->>'ValidUntil')::timestamptz>clock_timestamp() OR
      NOT EXISTS (SELECT FROM intents i WHERE i.login=session_user AND i.actor=a.admission->>'WorkerID'
                  AND i.request->>0='acquire' AND i.result-'ValidUntil'=a.admission-'ValidUntil')
   THEN RAISE SQLSTATE 'P1004'; END IF;
   RETURN coalesce(a.outcome,'null'::jsonb);
 WHEN 'lookup' THEN
   SELECT * INTO a FROM attempts WHERE id=arg->>'attempt' AND project=p
    AND task=k AND generation=(arg->>'generation')::bigint;
   IF NOT FOUND THEN RETURN '{"Status":"absent"}'; END IF;
   IF a.outcome IS NOT NULL THEN RETURN jsonb_build_object('Status','finished','Outcome',a.outcome); END IF;
   IF (a.admission->>'ValidUntil')::timestamptz<=clock_timestamp() THEN RETURN '{"Status":"unknown"}'; END IF;
   result := '{"Status":"active"}';
   IF arg->>'owner'=a.admission->>'WorkerID' AND
      (session_user=current_user OR machine=a.admission->>'WorkerID') THEN
     result := result || jsonb_build_object('Grant',a.admission);
   END IF;
   RETURN result;
 ELSE RAISE SQLSTATE 'P1003';
 END CASE;
END $$;

CREATE OR REPLACE FUNCTION forge_tasks.ready(cards jsonb, fields jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
 SELECT NOT EXISTS (SELECT FROM jsonb_array_elements_text(fields->'DependsOn') AS dep(id)
                    WHERE cards->id->>'Status' IS DISTINCT FROM 'done')
$$;

-- Optional workspaces are embedded in the same project snapshot as cards.
-- Legacy clients can still edit Fields. Their writes must also observe
-- cycles through feature milestones (implementation vs. completion).
CREATE OR REPLACE FUNCTION forge_tasks.valid_graph(cards jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
 WITH RECURSIVE nodes AS (
   SELECT key AS id, value->'Fields'->'DependsOn' AS deps,
          value#>'{Workspace,details,feature}' AS f FROM jsonb_each(cards)
 ), external_inputs(first_id,dep) AS (
   -- A feature has one writable ref. Even a dependency declared by its
   -- last member must be complete before the first one claims that ref.
   SELECT first.id,d.k FROM nodes first JOIN nodes m ON first.f->>'id'=m.f->>'id'
     CROSS JOIN LATERAL jsonb_array_elements_text(m.deps) d(k)
     WHERE first.f->>'position'='1'
       AND cards->d.k#>>'{Workspace,details,feature,id}' IS DISTINCT FROM first.f->>'id'
       AND cards->d.k->>'Status' IS DISTINCT FROM 'done'
 ), edges(src,dst) AS (
   SELECT 'done/'||id, id FROM nodes
   UNION ALL SELECT id, 'done/'||jsonb_array_elements_text(deps) FROM nodes
   UNION ALL SELECT first_id, 'done/'||dep FROM external_inputs
   UNION ALL SELECT n.id, m.id FROM nodes n JOIN nodes m ON n.f->>'id'=m.f->>'id'
     WHERE (n.f->>'position')::int=(m.f->>'position')::int+1
   UNION ALL SELECT 'done/'||n.id, m.id FROM nodes n JOIN nodes m ON n.f->>'id'=m.f->>'id'
     WHERE n.f->>'policy'<>'immediate'
 ), paths(src,dst) AS (
   SELECT * FROM edges UNION SELECT p.src,e.dst FROM paths p JOIN edges e ON p.dst=e.src
 )
 SELECT NOT EXISTS(SELECT FROM nodes, jsonb_array_elements_text(deps) d(k)
                   WHERE k IS NULL OR NOT cards ? k)
    AND NOT EXISTS(SELECT FROM external_inputs WHERE cards->first_id->>'Status' IN ('running','verified','done'))
    AND NOT EXISTS(SELECT FROM paths WHERE src=dst)
    AND NOT EXISTS(SELECT FROM nodes n JOIN nodes m ON n.f->>'id'=m.f->>'id' AND n.id<>m.id
                   WHERE n.f-'position'<>m.f-'position' OR n.f->>'position'=m.f->>'position')
$$;

-- A second attempt can produce the same Git commit. The admission belongs
-- to the exact previous implementation, not just its object name.
CREATE OR REPLACE FUNCTION forge_tasks.uses_input(proof jsonb, parent jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $$
 SELECT coalesce(
   proof->>'base'=parent->>'commit' AND proof->>'authority'=parent->>'authority'
   AND proof->>'inputAttemptId'=parent->>'attemptId'
   AND proof->'inputGeneration'=parent->'generation'
   AND proof->'inputRevision'=parent->'revision',false)
$$;

-- Recheck the entire prefix at queue, release and Acquire under the project
-- lock. A status alone or a single valid immediate parent is insufficient.
CREATE OR REPLACE FUNCTION forge_tasks.admissible(cards jsonb, card jsonb) RETURNS boolean
LANGUAGE plpgsql STABLE SET search_path = pg_catalog, forge_tasks, pg_temp AS $$
DECLARE
 f jsonb := card#>'{Workspace,details,feature}';
 step int := 1; m jsonb; proof jsonb; previous jsonb;
BEGIN
 IF NOT ready(cards,card->'Fields') OR card#>'{Workspace,details,autonomous}' = 'false'::jsonb
 THEN RETURN false; END IF;
 IF f IS NULL OR f='null'::jsonb THEN RETURN true; END IF;
 IF coalesce((f->>'size')::int,0) NOT BETWEEN 1 AND 256 OR
    coalesce((f->>'position')::int,0) NOT BETWEEN 1 AND (f->>'size')::int THEN RETURN false; END IF;
 IF f->>'position'='1' AND EXISTS(
     SELECT FROM jsonb_each(cards) m
       CROSS JOIN LATERAL jsonb_array_elements_text(m.value#>'{Fields,DependsOn}') d(k)
       WHERE m.value#>>'{Workspace,details,feature,id}'=f->>'id'
         AND m.key<>card->>'TaskID'
         AND cards->d.k#>>'{Workspace,details,feature,id}' IS DISTINCT FROM f->>'id'
         AND cards->d.k->>'Status' IS DISTINCT FROM 'done')
 THEN RETURN false; END IF;
 FOR m IN SELECT value FROM jsonb_each(cards)
           WHERE value#>>'{Workspace,details,feature,id}'=f->>'id'
             AND (value#>>'{Workspace,details,feature,position}')::int < (f->>'position')::int
           ORDER BY (value#>>'{Workspace,details,feature,position}')::int LOOP
   proof := m#>'{Workspace,implementation}';
   IF m->>'Status' NOT IN ('verified','done') OR
      m#>'{Workspace,details,feature}' IS DISTINCT FROM f || jsonb_build_object('position',step) OR
      proof->>'taskId' IS DISTINCT FROM m->>'TaskID' OR proof->>'projectId' IS DISTINCT FROM card->>'ProjectID' OR
      proof->'generation' IS DISTINCT FROM m->'Generation' OR
      proof->>'authority' IS DISTINCT FROM (SELECT authority::text FROM dataset) OR
      coalesce(proof->>'commit','') !~ '^[0-9a-f]{40}$' OR
      (previous IS NOT NULL AND NOT uses_input(proof,previous))
   THEN RETURN false; END IF;
   previous := proof;
   step := step+1;
 END LOOP;
 IF previous IS NOT NULL AND card->>'Status' IN ('verified','done') AND
    NOT uses_input(card#>'{Workspace,implementation}',previous)
 THEN RETURN false; END IF;
 RETURN step=(f->>'position')::int;
END $$;

-- Only the task owner may supply implementation or delivery evidence.
-- Keep earlier entries append-only even for direct calls to the private RPC.
CREATE OR REPLACE FUNCTION forge_tasks.validate_projection(op text, actor_id text, card jsonb, arg jsonb)
RETURNS void LANGUAGE plpgsql SET search_path = pg_catalog, forge_tasks, pg_temp AS $$
DECLARE
 old jsonb := card->'Workspace'; candidate jsonb := arg->'candidate';
 w jsonb := candidate->'Workspace'; entry jsonb := w->'journal'->-1;
 phase text := card->>'Status'; target text := candidate->>'Status';
 impl jsonb := old->'implementation'; r jsonb := arg->'order';
 required jsonb; received jsonb; deploying boolean;
BEGIN
 IF candidate->'ProjectID' IS DISTINCT FROM card->'ProjectID' OR
    candidate->'TaskID' IS DISTINCT FROM card->'TaskID' OR
    candidate->'Generation' IS DISTINCT FROM card->'Generation' OR
    (w->>'version')::bigint IS DISTINCT FROM coalesce((old->>'version')::bigint,0)+1 OR
    entry->>'actor' IS DISTINCT FROM actor_id OR
    (entry->>'sequence')::bigint IS DISTINCT FROM jsonb_array_length(w->'journal')::bigint OR
    (candidate->>'Revision') IS NULL OR
    (w->'journal')-(-1) IS DISTINCT FROM coalesce(nullif(old->'journal','null'),'[]') OR
    (old IS NOT NULL AND (w->'author' IS DISTINCT FROM old->'author' OR
      w->'createdAt' IS DISTINCT FROM old->'createdAt' OR w->'number' IS DISTINCT FROM old->'number')) OR
    (old IS NULL AND w->>'author' IS DISTINCT FROM actor_id) OR
    target IS NULL OR (w->>'archived')::boolean IS DISTINCT FROM (target IN ('cancelled','done'))
 THEN RAISE SQLSTATE 'P1004'; END IF;

 IF op='create-full' AND (target<>'pending' OR candidate->'Revision' IS DISTINCT FROM '1'::jsonb OR
   jsonb_typeof(arg#>'{edit,details}') IS DISTINCT FROM 'object' OR
   jsonb_typeof(arg#>'{edit,fields}') IS DISTINCT FROM 'object' OR
   w->'details' IS DISTINCT FROM arg#>'{edit,details}' OR
   coalesce(nullif(w->'attachments','null'),'[]') IS DISTINCT FROM coalesce(arg#>'{edit,attachments}','[]'))
 THEN RAISE SQLSTATE 'P1004'; END IF;
 IF op IN ('create-full','amend','annotate') THEN
   IF phase IN ('done','cancelled') OR entry->>'kind' IN ('intent','confirmed','attempt') OR
      (arg#>>'{edit,version}')::bigint IS DISTINCT FROM coalesce((old->>'version')::bigint,0) OR
      EXISTS (SELECT FROM jsonb_array_elements(nullif(old->'history','null')) WITH ORDINALITY AS h(item,n)
              WHERE (w->'history')->(n::int-1) IS DISTINCT FROM item) OR
      EXISTS (SELECT FROM jsonb_array_elements(nullif(old->'marks','null')) WITH ORDINALITY AS h(item,n)
              WHERE (w->'marks')->(n::int-1) IS DISTINCT FROM item) OR
      w->'implementation' IS DISTINCT FROM coalesce(impl,'null') OR
      (nullif(impl,'null') IS NOT NULL AND w#>'{details,feature}' IS DISTINCT FROM old#>'{details,feature}') OR
      w->'receipts' IS DISTINCT FROM coalesce(old->'receipts','null') OR
      w->'deployment' IS DISTINCT FROM old->'deployment' OR
      candidate->'Fields' IS DISTINCT FROM coalesce(nullif(arg#>'{edit,fields}','null'),card->'Fields') OR
      (candidate->>'Revision')::bigint NOT BETWEEN (card->>'Revision')::bigint AND (card->>'Revision')::bigint+1
   THEN RAISE SQLSTATE 'P1004'; END IF;
   IF target<>phase AND NOT coalesce((
      (phase IN ('queued','blocked') AND target IN ('queued','blocked')) OR
      (phase<>'running' AND old->'deployment' IS NULL AND coalesce(nullif(old->'receipts','null'),'[]')='[]'
       AND ((target='cancelled' AND arg#>>'{edit,cancel}'='true') OR
            (phase='verified' AND target='failed' AND arg#>>'{edit,revoke}'='true')))),false)
   THEN RAISE SQLSTATE 'P1004'; END IF;
   IF phase IN ('running','verified') OR op='annotate' THEN
     IF candidate->'Fields' IS DISTINCT FROM card->'Fields' OR
        (old IS NOT NULL AND w->'details' IS DISTINCT FROM old->'details') OR
        (old IS NULL AND (w#>>'{details,feature}' IS NOT NULL OR w#>>'{details,autonomous}' IS NOT NULL OR
                          w#>>'{details,orders}' IS NOT NULL OR w#>>'{details,planId}'<>'')) OR
        (SELECT coalesce(jsonb_agg(a),'[]') FROM jsonb_array_elements(nullif(old->'attachments','null')) a WHERE a->>'purpose'='input')
          IS DISTINCT FROM
        (SELECT coalesce(jsonb_agg(a),'[]') FROM jsonb_array_elements(nullif(w->'attachments','null')) a WHERE a->>'purpose'='input')
     THEN RAISE SQLSTATE 'P1004'; END IF;
   END IF;
   IF op='annotate' AND (phase<>target OR candidate->'Revision' IS DISTINCT FROM card->'Revision' OR
      arg#>>'{edit,attachments}' IS NOT NULL OR arg#>>'{edit,detachIds}' IS NOT NULL OR
      arg#>>'{edit,attachment}' IS NOT NULL OR coalesce(arg#>>'{edit,detach}','')<>'' OR
      w->'attachments' IS DISTINCT FROM coalesce(old->'attachments','null') OR
      (old IS NOT NULL AND old-ARRAY['journal','version','updatedAt'] IS DISTINCT FROM w-ARRAY['journal','version','updatedAt']))
   THEN RAISE SQLSTATE 'P1004'; END IF;
   RETURN;
 END IF;

 IF candidate->'Fields' IS DISTINCT FROM card->'Fields' OR
    (candidate->>'Revision')::bigint IS DISTINCT FROM (card->>'Revision')::bigint+1 OR
    w-ARRAY['journal','version','updatedAt','archived','implementation','receipts','deployment']
      IS DISTINCT FROM old-ARRAY['journal','version','updatedAt','archived','implementation','receipts','deployment']
 THEN RAISE SQLSTATE 'P1004'; END IF;
 IF op='finish' THEN
   IF target<>'verified' OR w->'implementation' IS DISTINCT FROM (arg#>>'{outcome,Proof}')::jsonb OR
      w->'receipts' IS DISTINCT FROM 'null'::jsonb OR w ? 'deployment'
   THEN RAISE SQLSTATE 'P1004'; END IF;
   RETURN;
 END IF;

 IF phase<>'verified' OR w->'implementation' IS DISTINCT FROM impl OR
    impl->>'workerId' IS DISTINCT FROM actor_id OR impl->>'attemptId' IS DISTINCT FROM r->>'attemptId' OR
    impl->>'commit' IS DISTINCT FROM r->>'commit' THEN RAISE SQLSTATE 'P1004'; END IF;
 required := coalesce(nullif(old#>'{details,orders}','null'),'[]');
 IF old#>>'{details,feature}' IS NOT NULL AND NOT required ? 'deploy' THEN required := required || '["deploy"]'; END IF;
 received := coalesce(nullif(old->'receipts','null'),'[]');
 IF NOT coalesce(required ? (r->>'id'),false) OR EXISTS (SELECT FROM jsonb_array_elements(received) v WHERE v->>'id'=r->>'id')
 THEN RAISE SQLSTATE 'P1004'; END IF;
 deploying := r->>'id'='deploy' AND r->>'evidence'='';
 IF deploying THEN
   IF old ? 'deployment' OR w->'deployment' IS DISTINCT FROM r OR target<>'verified' OR
      w->'receipts' IS DISTINCT FROM old->'receipts' THEN RAISE SQLSTATE 'P1004'; END IF;
 ELSE
   IF coalesce(btrim(r->>'evidence'),'')='' OR
      (r->>'id'='deploy' AND (w ? 'deployment' OR old->'deployment' IS DISTINCT FROM r || '{"evidence":""}')) OR
      (r->>'id'<>'deploy' AND w->'deployment' IS DISTINCT FROM old->'deployment') OR
      w->'receipts' IS DISTINCT FROM received || r OR
      target IS DISTINCT FROM (CASE WHEN jsonb_array_length(required)=jsonb_array_length(received)+1 THEN 'done' ELSE 'verified' END)
   THEN RAISE SQLSTATE 'P1004'; END IF;
 END IF;
END $$;

-- Caller holds the project row lock. The counter, event, receipt and card
-- commit together, including each child made ready by the same Finish.
CREATE OR REPLACE FUNCTION forge_tasks.persist(p text, card jsonb, deleted boolean) RETURNS void
LANGUAGE plpgsql SET search_path = pg_catalog, forge_tasks, pg_temp AS $$
DECLARE k text := card->>'TaskID'; n bigint;
BEGIN
 UPDATE projects SET seq=seq+1,
  cards=CASE WHEN deleted THEN cards-k ELSE jsonb_set(cards,ARRAY[k],card) END
  WHERE id=p RETURNING seq INTO n;
 INSERT INTO changes VALUES (p,n,jsonb_build_object('ProjectID',p,'TaskID',k,
   'Revision',card->'Revision','Deleted',deleted,'At',clock_timestamp()));
END $$;

CREATE OR REPLACE FUNCTION forge_tasks.write(op text, actor_id text, intent_key text, arg jsonb)
RETURNS jsonb LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, forge_tasks, pg_temp SET timezone='UTC' AS $$
DECLARE
 p text := arg->>'project'; k text := arg->>'task';
 fields jsonb := arg->'fields'; claim jsonb := arg->'claim'; receipt intents;
 initialize boolean := op='create-workspace';
 request_body jsonb := jsonb_build_array(CASE WHEN initialize THEN 'create' ELSE op END,arg-'candidate'-'prepare');
 prepare boolean := coalesce((arg->>'prepare')::boolean,false);
 projected boolean := op IN ('create-full','amend','annotate','resolve-order') OR (op='finish' AND arg#>>'{outcome,Status}'='verified');
 proof jsonb; ws jsonb; orders boolean; next_phase text; stamp text;
 machine text; proj projects; card jsonb; child jsonb; result jsonb;
 rev bigint; gen bigint; phase text; a attempts; admission jsonb; expiry timestamptz;
 execution boolean := op IN ('acquire','renew','finish','fail-unstarted','fail-interrupted');
 pattern constant text := '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$';
BEGIN
 -- Preserve the v1 create intent fingerprint across an upgrade.
 IF initialize THEN op := 'create'; END IF;
 IF arg ? 'authority' AND arg->>'authority' IS DISTINCT FROM (SELECT authority::text FROM dataset)
 THEN RAISE SQLSTATE 'P1008'; END IF;
 IF coalesce(actor_id,'')='' OR coalesce(intent_key,'')='' OR coalesce(p,'') !~ pattern
    OR op IS NULL OR (NOT execution AND op NOT IN ('register','create','replace','delete','queue','create-full','amend','annotate','resolve-order'))
 THEN RAISE SQLSTATE 'P1003'; END IF;
 -- Serialize revocation with writes, including reads of prior receipts.
 SELECT worker_id INTO machine FROM bindings WHERE login=session_user AND project=p FOR SHARE;
 IF NOT FOUND AND session_user<>current_user THEN RAISE SQLSTATE 'P1001'; END IF;
 IF op IN ('annotate','resolve-order') THEN
   IF actor_id !~ pattern OR (session_user<>current_user AND machine IS DISTINCT FROM actor_id)
   THEN RAISE SQLSTATE 'P1004'; END IF;
 ELSIF execution THEN
   IF actor_id IS DISTINCT FROM claim->>'WorkerID' OR actor_id !~ pattern OR
      coalesce(claim->>'AttemptID','') !~ pattern OR claim->>'ProjectID' IS DISTINCT FROM p OR
      claim->>'TaskID' IS DISTINCT FROM k OR
      (session_user<>current_user AND machine IS DISTINCT FROM actor_id)
   THEN RAISE SQLSTATE 'P1004'; END IF;
 ELSIF machine IS NOT NULL AND session_user<>current_user THEN RAISE SQLSTATE 'P1004';
 END IF;

 -- Serialize identical keys even if a conflicting request names another project.
 PERFORM pg_advisory_xact_lock(hashtextextended(jsonb_build_array(session_user,actor_id,intent_key)::text,0));
 SELECT * INTO receipt FROM intents WHERE login=session_user AND actor=actor_id AND key=intent_key;
 IF FOUND THEN
   IF receipt.request<>request_body THEN RAISE SQLSTATE 'P1005'; END IF;
   IF prepare THEN RETURN jsonb_build_object('Replay',receipt.result); END IF;
   RETURN receipt.result;
 END IF;
 IF op='register' THEN
   INSERT INTO projects(id,root) VALUES(p,arg->>'root') ON CONFLICT DO NOTHING;
   IF (SELECT root FROM projects WHERE id=p) IS DISTINCT FROM arg->>'root' THEN RAISE SQLSTATE 'P1004'; END IF;
   result := jsonb_build_object('ProjectID',p,'Name',p);
 ELSE
   SELECT * INTO proj FROM projects WHERE id=p FOR UPDATE;
   IF NOT FOUND THEN RAISE SQLSTATE 'P1001'; END IF;
   IF op IN ('create','create-full') THEN
     IF op='create-full' THEN
       -- The two calls share an xact ID and a locked intent. Neither the
       -- browser nor the adapter chooses the projected task identifier.
       k := 't'||(left(encode(sha256(convert_to(jsonb_build_array(txid_current(),session_user,actor_id,
                 intent_key,p,arg->>'authority')::text,'UTF8')),'hex'),32)::uuid)::text;
       IF proj.cards ? k THEN RAISE SQLSTATE 'P1004'; END IF;
     ELSE
       k := 't'||gen_random_uuid()::text;
     END IF;
     card := jsonb_build_object('ProjectID',p,'TaskID',k,'Revision',0,'Generation',0,'Status','pending');
     IF initialize THEN
       stamp := rtrim(rtrim(to_char(clock_timestamp(),'YYYY-MM-DD"T"HH24:MI:SS.US'),'0'),'.') || 'Z';
       -- Same empty projection as taskservice.NewWorkspace, with a server-generated key.
       ws := '{"version":0,"archived":false,"history":null,"marks":null,"journal":null,
         "attachments":null,"implementation":null,"receipts":null,
         "details":{"kind":"","area":"","priority":0,"assignee":"","due":"","branch":"","repository":"",
         "sourceUrl":"","constraints":"","autonomous":null,"tags":null,"related":null,
         "checklist":null,"documents":null,"planId":"","feature":null,"orders":null}}';
       ws := ws || jsonb_build_object('author',actor_id,'createdAt',stamp,'updatedAt',stamp,
          'number',upper(left(encode(sha256(convert_to(p||'/'||k,'UTF8')),'hex'),10)));
       card := jsonb_set(card,'{Workspace}',ws);
     END IF;
   ELSE
     card := proj.cards->k;
     IF card IS NULL THEN RAISE SQLSTATE 'P1001'; END IF;
   END IF;
   phase := card->>'Status'; rev := (card->>'Revision')::bigint; gen := (card->>'Generation')::bigint;
   IF (NOT execution OR op='acquire') AND rev IS DISTINCT FROM (arg->>'rev')::bigint THEN
     RAISE SQLSTATE 'P1006';
   END IF;
   IF prepare AND projected THEN RETURN jsonb_build_object('Cards',proj.cards,'TaskID',k); END IF;
   IF projected THEN PERFORM validate_projection(op,actor_id,card,arg); END IF;
   IF (NOT execution AND NOT projected AND phase IN ('running','verified')) OR (op='replace' AND phase IN ('done','cancelled'))
   THEN RAISE SQLSTATE 'P1004'; END IF;

   CASE
   WHEN op IN ('create-full','amend','annotate','resolve-order') THEN
     IF op='resolve-order' AND NOT admissible(proj.cards,card) THEN RAISE SQLSTATE 'P1004'; END IF;
     IF op='amend' AND (arg#>>'{edit,cancel}'='true' OR
        card#>'{Workspace,details,feature}' IS DISTINCT FROM arg#>'{candidate,Workspace,details,feature}')
        AND EXISTS(SELECT FROM jsonb_each(proj.cards) m
          WHERE m.value#>>'{Workspace,details,feature,id}'=card#>>'{Workspace,details,feature,id}'
            AND (m.value->>'Status'='running' OR m.value#>>'{Workspace,implementation}' IS NOT NULL))
     THEN RAISE SQLSTATE 'P1004'; END IF;
     card := arg->'candidate';
     IF NOT valid_graph(jsonb_set(proj.cards,ARRAY[k],card)) THEN RAISE SQLSTATE 'P1007'; END IF;
     phase := card->>'Status';
     rev := (card->>'Revision')::bigint-1;
   WHEN op IN ('create','replace') THEN
     IF jsonb_typeof(fields->'Title') IS DISTINCT FROM 'string' OR
        btrim(fields->>'Title')='' OR length(fields->>'Title')>512 OR
        jsonb_typeof(fields->'Description') IS DISTINCT FROM 'string' OR length(fields->>'Description')>16384 OR
        jsonb_typeof(fields->'Criteria') IS DISTINCT FROM 'array' OR
        jsonb_typeof(fields->'DependsOn') IS DISTINCT FROM 'array' OR
        EXISTS(SELECT FROM jsonb_array_elements(fields->'Criteria') AS c(v)
               WHERE jsonb_typeof(v)<>'string' OR btrim(v#>>'{}')='' OR length(v#>>'{}')>1024)
     THEN RAISE SQLSTATE 'P1003'; END IF;
     card := card || jsonb_build_object('Fields',fields);
     IF EXISTS (SELECT FROM jsonb_array_elements(fields->'DependsOn') AS dep(v)
                WHERE jsonb_typeof(v)<>'string') OR NOT valid_graph(jsonb_set(proj.cards,ARRAY[k],card))
     THEN RAISE SQLSTATE 'P1007'; END IF;
     IF phase='queued' AND NOT admissible(proj.cards,card) THEN phase := 'blocked';
     ELSIF phase='blocked' AND admissible(proj.cards,card) THEN phase := 'pending'; END IF;
   WHEN op='delete' THEN
     IF card ? 'Workspace' AND (phase<>'pending' OR card#>>'{Workspace,version}' IS DISTINCT FROM '0')
     THEN RAISE SQLSTATE 'P1004'; END IF;
     IF EXISTS (SELECT FROM jsonb_each(proj.cards) WHERE value->'Fields'->'DependsOn' ? k
                  OR value#>'{Workspace,details,related}' ? k)
     THEN RAISE SQLSTATE 'P1007'; END IF;
   WHEN op='queue' THEN
     IF phase NOT IN ('pending','failed') THEN RAISE SQLSTATE 'P1004'; END IF;
     gen := gen+1;
     phase := CASE WHEN admissible(proj.cards,card) THEN 'queued' ELSE 'blocked' END;
   WHEN op='acquire' THEN
     IF phase<>'queued' OR (claim->>'ExpectedRevision')::bigint IS DISTINCT FROM rev OR
        (claim->>'Generation')::bigint IS DISTINCT FROM gen OR NOT admissible(proj.cards,card)
     THEN RAISE SQLSTATE 'P1004'; END IF;
     admission := claim || jsonb_build_object('Fence',gen_random_uuid(),'ValidUntil',clock_timestamp()+interval '60 seconds');
     INSERT INTO attempts VALUES(claim->>'AttemptID',p,k,gen,admission,NULL) ON CONFLICT DO NOTHING;
     IF NOT FOUND THEN RAISE SQLSTATE 'P1004'; END IF;
     result := admission; phase := 'running';
   WHEN op IN ('renew','finish','fail-unstarted','fail-interrupted') THEN
     SELECT * INTO a FROM attempts WHERE id=claim->>'AttemptID' AND project=p AND task=k FOR UPDATE;
     IF NOT FOUND OR a.outcome IS NOT NULL OR phase<>'running' OR gen<>a.generation OR
        rev IS DISTINCT FROM (claim->>'ExpectedRevision')::bigint+1
     THEN RAISE SQLSTATE 'P1004'; END IF;
     expiry := (a.admission->>'ValidUntil')::timestamptz;
     IF expiry IS NULL OR NOT isfinite(expiry) OR expiry='0001-01-01 00:00:00+00' OR coalesce(a.admission->>'Fence','')=''
     THEN RAISE SQLSTATE 'P1004'; END IF;
     IF op IN ('fail-unstarted','fail-interrupted') THEN
       -- This recovery path has no live grant. Require the exact claim and
       -- the acquiring login's receipt, even after a Worker ID is reassigned.
       IF (op='fail-interrupted' AND (a.admission->>'Fence' IS DISTINCT FROM arg->>'fence' OR intent_key !~ pattern)) OR
          expiry>clock_timestamp() OR a.admission-'ValidUntil'-'Fence' IS DISTINCT FROM claim OR
          NOT EXISTS (SELECT FROM intents AS i WHERE i.login=session_user AND i.actor=actor_id AND
                      i.request->>0='acquire' AND i.result-'ValidUntil'=a.admission-'ValidUntil')
       THEN RAISE SQLSTATE 'P1004'; END IF;
       phase := 'failed';
       UPDATE attempts SET outcome=jsonb_build_object('Status',phase,'ReportID',
           CASE WHEN op='fail-interrupted' THEN intent_key ELSE 'r'||a.id END) WHERE id=a.id;
     ELSIF a.admission-'ValidUntil' IS DISTINCT FROM claim-'ValidUntil' OR
           (claim->>'ValidUntil')::timestamptz IS DISTINCT FROM expiry OR expiry<=clock_timestamp()
     THEN RAISE SQLSTATE 'P1004';
     ELSIF op='renew' THEN
       result := a.admission || jsonb_build_object('ValidUntil',greatest(expiry+interval '1 microsecond',clock_timestamp()+interval '60 seconds'));
       UPDATE attempts SET admission=result WHERE id=a.id;
     ELSE
       phase := arg->'outcome'->>'Status';
       IF phase IS NULL OR phase NOT IN ('done','verified','review','failed','cancelled') THEN RAISE SQLSTATE 'P1004'; END IF;
       IF coalesce(arg->'outcome'->>'ReportID','') !~ pattern THEN RAISE SQLSTATE 'P1003'; END IF;
       ws := card->'Workspace';
       orders := ws#>>'{details,feature}' IS NOT NULL OR
                 coalesce(jsonb_array_length(nullif(ws#>'{details,orders}','null')),0)>0;
       IF phase='verified' THEN
         proof := arg#>'{candidate,Workspace,implementation}';
         IF NOT orders OR NOT admissible(proj.cards,card) OR
            proof->>'authority' IS DISTINCT FROM (SELECT authority::text FROM dataset) OR
            proof->>'workerId' IS DISTINCT FROM actor_id OR proof->>'attemptId' IS DISTINCT FROM a.id OR
            proof->>'projectId' IS DISTINCT FROM p OR proof->>'taskId' IS DISTINCT FROM k OR
            proof->>'reportId' IS DISTINCT FROM arg#>>'{outcome,ReportID}' OR
            proof->'generation' IS DISTINCT FROM card->'Generation' OR proof->'revision' IS DISTINCT FROM claim->'ExpectedRevision' OR
            coalesce(proof->>'base','') !~ '^[0-9a-f]{40}$' OR coalesce(proof->>'commit','') !~ '^[0-9a-f]{40}$' OR
            coalesce(proof->>'tree','') !~ '^[0-9a-f]{40}$' OR coalesce(proof->>'sha256','') !~ '^[0-9a-f]{64}$' OR
            coalesce(proof->>'verification','')='' OR proof->>'commit'=proof->>'base' OR
            EXISTS(SELECT FROM jsonb_each(proj.cards) WHERE value#>>'{Workspace,details,feature,id}'=ws#>>'{details,feature,id}'
                   AND (value#>>'{Workspace,details,feature,position}')::int=(ws#>>'{details,feature,position}')::int-1
                   AND NOT uses_input(proof,value#>'{Workspace,implementation}'))
         THEN RAISE SQLSTATE 'P1004'; END IF;
         card := arg->'candidate';
       ELSIF (phase='done' AND orders) OR coalesce(arg#>>'{outcome,Proof}','')<>'' THEN
         RAISE SQLSTATE 'P1004';
       ELSIF ws IS NOT NULL THEN
         -- Match Go's RFC3339Nano, including removal of trailing zeroes.
         stamp := rtrim(rtrim(to_char(clock_timestamp(),'YYYY-MM-DD"T"HH24:MI:SS.US'),'0'),'.') || 'Z';
         ws := ws || jsonb_build_object('updatedAt',stamp,'version',(ws->>'version')::bigint+1,
           'archived',phase IN ('done','cancelled'),'journal',coalesce(nullif(ws->'journal','null'),'[]') ||
           jsonb_build_object('actor',actor_id,'at',stamp,'kind','attempt','attemptId',a.id,'text',phase,
             'evidence',arg#>>'{outcome,ReportID}','orderId','','documentId','','attachmentId','',
             'sequence',coalesce(jsonb_array_length(nullif(ws->'journal','null')),0)+1));
         card := jsonb_set(card,'{Workspace}',ws);
       END IF;
       UPDATE attempts SET outcome=arg->'outcome' WHERE id=a.id;
     END IF;
   END CASE;
   IF op<>'renew' THEN
     card := card || jsonb_build_object('Revision',rev+1,'Generation',gen,'Status',phase);
     PERFORM persist(p,card,op='delete');
     IF op<>'acquire' THEN result := card; END IF;
     IF projected OR op='replace' OR (op='finish' AND phase='done') THEN
       proj.cards := jsonb_set(proj.cards,ARRAY[k],card);
       FOR child IN SELECT value FROM jsonb_each(proj.cards) WHERE key<>k AND value->>'Status' IN ('queued','blocked') ORDER BY key LOOP
         next_phase := CASE WHEN admissible(proj.cards,child) THEN 'queued' ELSE 'blocked' END;
         IF child->>'Status'<>next_phase THEN
           PERFORM persist(p,child || jsonb_build_object('Status',next_phase,'Revision',(child->>'Revision')::bigint+1),false);
         END IF;
       END LOOP;
     END IF;
   END IF;
 END IF;
 INSERT INTO intents VALUES(session_user,actor_id,intent_key,request_body,result);
 RETURN result;
END $$;

REVOKE ALL ON ALL TABLES IN SCHEMA forge_tasks FROM PUBLIC;
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA forge_tasks FROM PUBLIC;
DO $$
DECLARE role_name text;
BEGIN
 FOR role_name IN SELECT rolname FROM pg_roles WHERE rolname IN ('anon','authenticated') LOOP
   EXECUTE format('REVOKE ALL ON SCHEMA forge_tasks FROM %I',role_name);
   EXECUTE format('REVOKE ALL ON ALL TABLES IN SCHEMA forge_tasks FROM %I',role_name);
   EXECUTE format('REVOKE ALL ON ALL FUNCTIONS IN SCHEMA forge_tasks FROM %I',role_name);
 END LOOP;
END $$;
COMMIT;
