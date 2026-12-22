/* ============================================================
   parsers/mongodb — explain output (queryPlanner / executionStats)
   ============================================================
   A find explains as queryPlanner.winningPlan plus, when it ran,
   executionStats.executionStages with the same stages and their counts. The
   slot-based engine (SBE) gives winningPlan.queryPlan instead, and its
   executionStages are lower-level stages that point back to queryPlan nodes
   by planNodeId. An aggregation explains as stages[]: a $cursor stage that
   holds the find-like part, then the stages Mongo ran outside it. */

function num(v){
  if(v == null || v === '') return null;
  if(typeof v === 'object' && v){
    for(const k of ['$numberInt', '$numberLong', '$numberDouble', '$numberDecimal']) if(v[k] != null) return num(v[k]);
    return null;
  }
  const n = Number(v);
  return Number.isFinite(n) ? n : null;
}

function escHtml(s){
  return (s == null ? '' : String(s)).replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));
}

const compact = v => JSON.stringify(v);
let nodeSeq = 0;

// The child stages of a plan or stats node, whatever the field is called
// (inputStage, inputStages, outerStage, innerStage, thenStage, ...).
function childStages(p){
  const out = [];
  Object.entries(p).forEach(([k, v]) => {
    if(k === 'queryPlan' || k === 'slotBasedPlan') return;
    if(Array.isArray(v)) v.forEach(x => { if(x && typeof x === 'object' && x.stage) out.push(x); });
    else if(v && typeof v === 'object' && v.stage) out.push(v);
  });
  return out;
}

// SBE stats: the highest stage for each planNodeId carries what that plan
// node returned; a lower "scan" or "seek" stage of the same node counts the
// documents it read (numReads), which becomes docsExamined.
function statsByPlanNode(stats, map = new Map()){
  if(!stats || typeof stats !== 'object') return map;
  if(stats.planNodeId != null){
    const seen = map.get(stats.planNodeId);
    const reads = num(stats.numReads);
    if(!seen) map.set(stats.planNodeId, { ...stats, docsExamined: stats.docsExamined ?? reads ?? undefined });
    else if(reads != null && seen.docsExamined == null) seen.docsExamined = reads;
  }
  childStages(stats).forEach(c => statsByPlanNode(c, map));
  return map;
}

const PROPS = ['direction', 'keyPattern', 'indexBounds', 'sortPattern', 'limitAmount', 'skipAmount', 'memLimit', 'type',
  'works', 'advanced', 'needTime', 'needYield', 'isEOF', 'docsExamined', 'keysExamined', 'seeks', 'dupsTested',
  'usedDisk', 'spills', 'spilledRecords', 'totalDataSizeSorted', 'peakTrackedMemBytes', 'isMultiKey', 'isUnique', 'isSparse', 'isPartial'];

function buildNode(p, stats, sbe){
  const s = sbe ? sbe.get(p.planNodeId) : stats;
  const name = p.stage || 'STAGE';
  const n = {
    engine: 'mongodb',
    phys: p.indexName ? name + ' ' + p.indexName : name,
    logical: name,
    nodeId: String(++nodeSeq),
    children: [],
    warnings: [],
    props: {}
  };
  const planChildren = childStages(p);
  // Classic stats mirror the plan tree, so walk them side by side.
  const statChildren = !sbe && s ? childStages(s) : [];
  n.children = planChildren.map((c, i) => buildNode(c, statChildren[i], sbe));

  n.objTable = p.nss ? String(p.nss).split('.').slice(1).join('.') : null;
  n.objIndex = p.indexName || null;
  const preds = [];
  if(p.filter) preds.push('filter ' + compact(p.filter));
  if(p.indexBounds) preds.push('bounds ' + compact(p.indexBounds));
  if(preds.length) n.predicate = preds.join('\n');

  if(s){
    n.actRows = num(s.nReturned);
    n.actExec = 1;
    n.actTimeStart = 0;
    n.actTimeEnd = num(s.executionTimeMillisEstimate);
    const examined = num(s.docsExamined) ?? num(s.keysExamined);
    if(examined != null) n.actRowsRead = examined;
  }
  PROPS.forEach(k => {
    const v = (s && s[k] != null) ? s[k] : p[k];
    if(v != null) n.props[k] = typeof v === 'object' ? compact(v) : String(v);
  });
  return n;
}

// A pipeline stage Mongo ran after the $cursor part, on top of it.
function pipelineNode(stage, child){
  const name = Object.keys(stage).find(k => k.startsWith('$')) || 'stage';
  const n = {
    engine: 'mongodb',
    phys: name,
    logical: 'Aggregation stage',
    nodeId: String(++nodeSeq),
    children: child ? [child] : [],
    warnings: [],
    props: { spec: compact(stage[name]) }
  };
  n.actRows = num(stage.nReturned);
  if(n.actRows != null) n.actExec = 1;
  n.actTimeStart = 0;
  n.actTimeEnd = num(stage.executionTimeMillisEstimate);
  ['usedDisk', 'spills', 'spilledRecords', 'peakTrackedMemBytes', 'totalDataSizeSortedBytesEstimate'].forEach(k => {
    if(stage[k] != null) n.props[k] = String(stage[k]);
  });
  return n;
}

// Builds the tree of a queryPlanner/executionStats pair (a find, or the
// $cursor stage of an aggregation).
function queryTree(planner, executionStats){
  const winning = planner && planner.winningPlan;
  if(!winning) return null;
  const plan = winning.queryPlan || winning;
  const stages = executionStats && executionStats.executionStages;
  const sbe = winning.queryPlan && stages ? statsByPlanNode(stages) : null;
  return buildNode(plan, winning.queryPlan ? null : stages, sbe);
}

function eachNode(node, fn){ fn(node); node.children.forEach(c => eachNode(c, fn)); }

// Mongo reports time, not cost: a node's share is its own time against the
// whole plan's, so the slowest stage stands out.
function costs(root){
  eachNode(root, n => { n.subtree = n.actTimeEnd || 0; });
  eachNode(root, n => { n.ownCost = Math.max(0, n.subtree - n.children.reduce((s, c) => s + (c.subtree || 0), 0)); });
  const total = root.subtree || 0;
  eachNode(root, n => { n.costPct = total > 0 ? (n.ownCost / total) * 100 : 0; });
}

function detect(root, findings){
  eachNode(root, n => {
    const stage = n.logical;
    if(stage === 'COLLSCAN'){
      n.warnings.push('warn');
      findings.push({ sev: 'warn', node: n, title: 'Collection scan',
        msg: 'MongoDB read every document of ' + escHtml(n.objTable || 'the collection') + '. An index on the filtered or sorted fields lets it read only the matching ones.' });
    }
    const docs = num(n.props.docsExamined);
    if(docs != null && docs > 1000 && n.actRows != null && docs > Math.max(1, n.actRows) * 10){
      n.warnings.push('warn');
      findings.push({ sev: docs > 100000 ? 'crit' : 'warn', node: n, title: 'Documents examined vs returned',
        msg: 'Examined ' + Math.round(docs).toLocaleString('en-US') + ' documents to return ' + Math.round(n.actRows).toLocaleString('en-US') + '.' });
    }
    if((stage === 'SORT' || n.phys === '$sort') && n.props.usedDisk === 'true'){
      n.warnings.push('crit');
      findings.push({ sev: 'crit', node: n, title: 'Sort spilled to disk', msg: 'The sort did not fit in memory. An index in sort order avoids sorting at all.' });
    } else if(stage === 'SORT'){
      findings.push({ sev: 'info', node: n, title: 'In-memory sort', msg: 'No index provides this order, so MongoDB sorted the documents in memory.' });
    }
  });
}

function summary(executionStats){
  if(!executionStats) return '';
  const parts = [];
  const returned = num(executionStats.nReturned);
  if(returned != null) parts.push('returned ' + returned.toLocaleString('en-US'));
  const docs = num(executionStats.totalDocsExamined);
  if(docs != null) parts.push(docs.toLocaleString('en-US') + ' documents examined');
  const keys = num(executionStats.totalKeysExamined);
  if(keys != null) parts.push(keys.toLocaleString('en-US') + ' index keys examined');
  const ms = num(executionStats.executionTimeMillis);
  if(ms != null) parts.push(ms + ' ms');
  return parts.join(', ');
}

export function parsePlan(text){
  nodeSeq = 0;
  let doc;
  try { doc = JSON.parse(text); } catch { return { ok: false, error: 'Could not parse the MongoDB explain output.', statements: [] }; }
  if(!doc || typeof doc !== 'object') return { ok: false, error: 'Could not read the MongoDB explain output.', statements: [] };

  let root = null;
  let stats = doc.executionStats || null;
  let planner = doc.queryPlanner || null;
  if(Array.isArray(doc.stages)){
    doc.stages.forEach(stage => {
      if(stage.$cursor){
        planner = stage.$cursor.queryPlanner;
        stats = stage.$cursor.executionStats || null;
        root = queryTree(planner, stats);
      } else {
        root = pipelineNode(stage, root);
      }
    });
  } else {
    root = queryTree(planner, stats);
  }
  if(!root) return { ok: false, error: 'Could not find a MongoDB plan in that explain output.', statements: [] };

  costs(root);
  const findings = [];
  detect(root, findings);
  const rejected = planner && Array.isArray(planner.rejectedPlans) ? planner.rejectedPlans.length : 0;
  const details = [summary(stats), rejected ? rejected + ' rejected plan' + (rejected === 1 ? '' : 's') : ''].filter(Boolean).join('; ');
  return {
    ok: true,
    statements: [{
      engine: 'mongodb',
      root,
      text: 'MongoDB explain' + (planner && planner.namespace ? ' of ' + planner.namespace : '') + (details ? ' (' + details + ')' : ''),
      findings,
      missingIndexPct: null
    }]
  };
}
