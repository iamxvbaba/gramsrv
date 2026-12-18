// tgcloud serverless runtime worker.
//
// One Node process runs modules in isolated V8 isolates. Protocol: newline
// delimited JSON on stdin/stdout. Go sends a "run" message; the worker sends
// "hostcall" messages for sdk.api/fetch/db and expects "hostresult" replies, then
// a final "result" message. Console output is captured inside the isolate.
//
// The isolate receives the module as a pre-bundled CommonJS string (produced by
// the Go esbuild bundler), so no npm resolution happens here. sdk/db builds
// parameterized SQL and executes it through the host, which owns the per-bot
// SQLite database.

import readline from 'node:readline';
import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';
import path from 'node:path';

// Resolve isolated-vm through CJS so TGCLOUD_RUNTIME_ROOT (a directory whose
// node_modules holds it) can point at the deployment's install.
const runtimeRoot = process.env.TGCLOUD_RUNTIME_ROOT;
const requireFrom = createRequire(runtimeRoot ? pathToFileURL(path.join(runtimeRoot, 'noop.js')) : import.meta.url);
const ivm = requireFrom('isolated-vm');

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });

let callSeq = 0;
let currentRunId = null;
const pendingHostCalls = new Map();
const completedHostCalls = new Map();
const hostSignal = new SharedArrayBuffer(4);
const hostSignalInt = new Int32Array(hostSignal);
let queue = Promise.resolve();

function writeLine(obj) {
  process.stdout.write(JSON.stringify(obj) + '\n');
}

function hostCall(name, payload) {
  const call = ++callSeq;
  const runId = currentRunId;
  return new Promise((resolve, reject) => {
    pendingHostCalls.set(call, { resolve, reject });
    writeLine({ id: runId, type: 'hostcall', call, name, payload });
  });
}

rl.on('line', (line) => {
  if (!line) return;
  let msg;
  try {
    msg = JSON.parse(line);
  } catch {
    return;
  }
  if (msg.type === 'hostresult') {
    const pending = pendingHostCalls.get(msg.call);
    if (!pending) return;
    pendingHostCalls.delete(msg.call);
    if (msg.ok) pending.resolve(msg.payload);
    else pending.reject(new Error(msg.error || 'host call failed'));
    return;
  }
  if (msg.type === 'run') {
    queue = queue.then(() => handleRun(msg)).catch((err) => {
      writeLine({ id: msg.id, ok: false, log: [], error: { message: String((err && err.message) || err) }, time: 0 });
    });
  }
  if (msg.type === 'schema') {
    queue = queue.then(() => handleSchema(msg)).catch((err) => {
      writeLine({ id: msg.id, type: 'schema', ok: false, tables: [], error: { message: String((err && err.message) || err) } });
    });
  }
});

// bootstrapFactory is serialized and evaluated inside the isolate. It builds the
// SDK (api, fetch, db query builder, console) and executes the bundle (received
// as the global __bundle).
function bootstrapFactory() {
  const stringify = (value) => {
    if (typeof value === 'string') return value;
    try {
      return JSON.stringify(value);
    } catch {
      return String(value);
    }
  };
  const log = (level, ...parts) => {
    __log(level, parts.map(stringify).join(' '));
  };
  const consoleShim = {
    log: (...a) => log('log', ...a),
    info: (...a) => log('inf', ...a),
    warn: (...a) => log('wrn', ...a),
    error: (...a) => log('err', ...a),
    debug: (...a) => log('dbg', ...a),
  };
  // Host calls are asynchronous on the Node side but the isolate handler expects
  // an awaitable result. Use a shared 4-byte readiness signal plus two plain
  // ivm.Callback functions: never hand an isolated-vm Reference to the isolate.
  const hostSignalView = new Int32Array(__hostSignal);
  let hostChain = Promise.resolve();
  const callHost = (name, payload) => {
    const run = hostChain.then(async () => {
      Atomics.store(hostSignalView, 0, 0);
      const token = await __hostStart(name, JSON.stringify(payload === undefined ? null : payload));
      let waitedMs = 0;
      let waitSupported = true;
      while (Atomics.load(hostSignalView, 0) === 0) {
        if (waitSupported) {
          try {
            Atomics.wait(hostSignalView, 0, 0, 1000);
          } catch {
            waitSupported = false;
          }
        } else {
          // Some runtimes disallow Atomics.wait on their main V8 isolate; the
          // isolate runs on its own thread here, so a bounded spin is safe.
          const deadline = Date.now() + 30000;
          while (Atomics.load(hostSignalView, 0) === 0 && Date.now() < deadline) {
            // spin
          }
          if (Atomics.load(hostSignalView, 0) === 0) {
            throw new Error('host call timed out');
          }
          break;
        }
        waitedMs += 1000;
        if (waitedMs > 30000) {
          throw new Error('host call timed out');
        }
      }
      const result = await __hostResult(token);
      if (typeof result !== 'string' || result.length === 0) {
        throw new Error('host call failed');
      }
      if (result[0] === 'E') {
        throw new Error(result.slice(1));
      }
      const json = result.slice(1);
      return json ? JSON.parse(json) : null;
    });
    hostChain = run.catch(() => {});
    return run;
  };

  const api = new Proxy({}, {
    get: (_t, method) => async (params) => {
      const envelope = await callHost('api', { method: String(method), params: params === undefined ? null : params });
      if (!envelope || envelope.ok !== true) {
        const failure = envelope || {};
        throw new BotApiError(failure.description || 'Bot API call failed', failure.error_code, String(method), failure.parameters || {});
      }
      return envelope.result === undefined ? null : envelope.result;
    },
  });
  const fetchShim = async (url, init) => {
    const response = await callHost('fetch', { url: String(url), init: init || {} });
    const body = (response && response.body) || '';
    return {
      ok: Boolean(response && response.ok),
      status: response ? response.status : 0,
      statusText: (response && response.statusText) || '',
      headers: (response && response.headers) || {},
      text: async () => body,
      json: async () => JSON.parse(body || 'null'),
    };
  };

  // ---- sdk/db -------------------------------------------------------------
  const hostDb = (mode, sql, params) => callHost('db', { mode, sql, params: params || [] });
  const quoteIdent = (name) => '"' + String(name).replace(/"/g, '""') + '"';
  const frag = (sql, params) => ({ __fragment: true, sql, params: params || [] });
  const isFrag = (value) => value && typeof value === 'object' && value.__fragment === true;
  const isCol = (value) => value && typeof value === 'object' && value.__column;
  const columnMode = (column) => column && column.__column && column.__column.options && column.__column.options.mode;

  const encode = (value, column) => {
    if (value === undefined || value === null) return null;
    switch (columnMode(column)) {
      case 'boolean':
        return value ? 1 : 0;
      case 'json':
        return JSON.stringify(value);
      case 'timestamp':
        return Math.floor((value instanceof Date ? value.getTime() : Number(value)) / 1000);
      case 'timestamp_ms':
        return value instanceof Date ? value.getTime() : Number(value);
      default:
        return value;
    }
  };

  const operand = (value, column) => {
    if (isCol(value)) return frag(quoteIdent(value.__column.name));
    if (isFrag(value)) return value;
    return frag('?', [encode(value, column)]);
  };
  const compare = (op, a, b) => {
    const l = operand(a);
    const r = operand(b);
    return frag('(' + l.sql + ' ' + op + ' ' + r.sql + ')', [...l.params, ...r.params]);
  };
  const joinAll = (keyword, exprs) => {
    const parts = exprs.map((e) => operand(e));
    return frag('(' + parts.map((p) => p.sql).join(' ' + keyword + ' ') + ')', parts.flatMap((p) => p.params));
  };
  const wrapAll = (keyword, exprs) => (exprs.length === 1 ? operand(exprs[0]) : joinAll(keyword, exprs));

  const sqlTag = (strings, ...values) => {
    const parts = Array.isArray(strings) ? strings : strings.raw;
    let text = parts[0];
    const params = [];
    for (let i = 0; i < values.length; i++) {
      const value = values[i];
      if (isCol(value)) {
        text += quoteIdent(value.__column.name);
      } else if (isFrag(value)) {
        text += value.sql;
        params.push(...value.params);
      } else {
        text += '?';
        params.push(encode(value));
      }
      text += parts[i + 1];
    }
    return frag(text, params);
  };
  sqlTag.raw = (text) => frag(text, []);

  const columnFactory = (name, options) => {
    const column = { __column: { name, options: options || {} } };
    column.primaryKey = (opts) => {
      column.__column.primaryKey = true;
      if (opts && opts.autoIncrement) column.__column.autoIncrement = true;
      return column;
    };
    column.notNull = () => {
      column.__column.notNull = true;
      return column;
    };
    column.unique = () => {
      column.__column.unique = true;
      return column;
    };
    column.default = (value) => {
      column.__column.default = value;
      return column;
    };
    column.references = () => {
      throw new Error('foreign keys are not supported');
    };
    column.deprecated = () => {
      column.__column.deprecated = true;
      return column;
    };
    column.generatedAlwaysAs = () => column;
    return column;
  };
  const constraintBuilder = () => {
    const constraint = {};
    constraint.on = () => constraint;
    constraint.where = () => constraint;
    return constraint;
  };
  const tableBuilder = (name, columns, extras) => {
    const t = { __table: name, __columns: columns };
    for (const key of Object.keys(columns)) t[key] = columns[key];
    t.deprecated = () => t;
    t.strict = () => t;
    t.withoutRowid = () => t;
    if (typeof extras === 'function') extras(t);
    return t;
  };
  const columnOf = (table, key) => (table[key] && table[key].__column ? table[key] : undefined);
  const columnName = (table, key) => {
    const column = columnOf(table, key);
    return column ? column.__column.name : key;
  };
  const orderOf = (direction) => (column) => {
    const o = operand(column);
    return { __order: o.sql + ' ' + direction, params: o.params };
  };

  const projectionSQL = (projection) => {
    if (!projection || projection === '*') return { sql: '*', params: [] };
    if (isCol(projection)) return { sql: quoteIdent(projection.__column.name), params: [] };
    if (isFrag(projection)) return { sql: projection.sql, params: projection.params };
    const parts = [];
    const params = [];
    for (const [alias, expr] of Object.entries(projection)) {
      const o = operand(expr);
      parts.push(o.sql + ' AS ' + quoteIdent(alias));
      params.push(...o.params);
    }
    return { sql: parts.join(', '), params };
  };

  const buildSelect = (state) => {
    const projection = projectionSQL(state.projection);
    let text = 'SELECT ' + (state.distinct ? 'DISTINCT ' : '') + projection.sql + ' FROM ' + quoteIdent(state.table.__table);
    const params = [...projection.params];
    if (state.where) {
      text += ' WHERE ' + state.where.sql;
      params.push(...state.where.params);
    }
    if (state.groupBy.length) {
      text += ' GROUP BY ' + state.groupBy.map((c) => operand(c).sql).join(', ');
      state.groupBy.forEach((c) => params.push(...operand(c).params));
    }
    if (state.having) {
      text += ' HAVING ' + state.having.sql;
      params.push(...state.having.params);
    }
    if (state.orderBy.length) {
      text += ' ORDER BY ' + state.orderBy.map((o) => o.__order).join(', ');
      state.orderBy.forEach((o) => params.push(...(o.params || [])));
    }
    if (state.limit != null) {
      text += ' LIMIT ?';
      params.push(state.limit);
    }
    if (state.offset != null) {
      text += ' OFFSET ?';
      params.push(state.offset);
    }
    return { sql: text, params };
  };

  const selectBuilder = (projection) => {
    const state = { projection, table: null, where: null, orderBy: [], limit: null, offset: null, groupBy: [], having: null, distinct: false };
    const builder = {
      from: (t) => ((state.table = t), builder),
      where: (...exprs) => ((state.where = wrapAll('AND', exprs)), builder),
      orderBy: (...orders) => ((state.orderBy = orders), builder),
      limit: (n) => ((state.limit = n), builder),
      offset: (n) => ((state.offset = n), builder),
      groupBy: (...cols) => ((state.groupBy = cols), builder),
      having: (e) => ((state.having = operand(e)), builder),
      distinct: () => ((state.distinct = true), builder),
      all: () => {
        const b = buildSelect(state);
        return hostDb('all', b.sql, b.params);
      },
      get: () => {
        const b = buildSelect(state);
        return hostDb('get', b.sql, b.params);
      },
      values: () => {
        const b = buildSelect(state);
        return hostDb('values', b.sql, b.params);
      },
    };
    return builder;
  };

  const conflictSet = (table, set, params) =>
    Object.entries(set || {})
      .map(([key, value]) => {
        if (isFrag(value)) {
          params.push(...value.params);
          return quoteIdent(columnName(table, key)) + ' = ' + value.sql;
        }
        params.push(encode(value, columnOf(table, key)));
        return quoteIdent(columnName(table, key)) + ' = ?';
      })
      .join(', ');

  const buildInsert = (state) => {
    const rows = state.values || [];
    if (!rows.length) throw new Error('insert requires values');
    const columns = [];
    const seen = new Set();
    for (const row of rows) {
      for (const key of Object.keys(row)) {
        if (!seen.has(key)) {
          seen.add(key);
          columns.push({ key, name: columnName(state.table, key), column: columnOf(state.table, key) });
        }
      }
    }
    const params = [];
    const valuesSQL = rows
      .map(
        (row) =>
          '(' +
          columns
            .map((col) => {
              const value = row[col.key];
              if (isFrag(value)) {
                params.push(...value.params);
                return value.sql;
              }
              params.push(encode(value, col.column));
              return '?';
            })
            .join(', ') +
          ')',
      )
      .join(', ');
    let text =
      'INSERT INTO ' +
      quoteIdent(state.table.__table) +
      ' (' +
      columns.map((col) => quoteIdent(col.name)).join(', ') +
      ') VALUES ' +
      valuesSQL;
    if (state.conflict) {
      if (state.conflict.kind === 'nothing') {
        text += ' ON CONFLICT DO NOTHING';
      } else {
        const targets = Array.isArray(state.conflict.target) ? state.conflict.target : [state.conflict.target];
        text +=
          ' ON CONFLICT (' +
          targets.map((t) => quoteIdent(t.__column ? t.__column.name : t)).join(', ') +
          ') DO UPDATE SET ' +
          conflictSet(state.table, state.conflict.set, params);
      }
    }
    if (state.returning) text += ' RETURNING *';
    return { sql: text, params };
  };

  const insertBuilder = (table) => {
    const state = { table, values: null, conflict: null, returning: false };
    const builder = {
      values: (v) => ((state.values = Array.isArray(v) ? v : [v]), builder),
      onConflictDoUpdate: (cfg) => ((state.conflict = Object.assign({ kind: 'update' }, cfg)), builder),
      onConflictDoNothing: (cfg) => ((state.conflict = Object.assign({ kind: 'nothing' }, cfg || {})), builder),
      returning: () => ((state.returning = true), builder),
      run: () => {
        const b = buildInsert(state);
        return hostDb('run', b.sql, b.params);
      },
    };
    return builder;
  };

  const buildAssignments = (table, set, params) =>
    Object.entries(set || {})
      .map(([key, value]) => {
        if (isFrag(value)) {
          params.push(...value.params);
          return quoteIdent(columnName(table, key)) + ' = ' + value.sql;
        }
        params.push(encode(value, columnOf(table, key)));
        return quoteIdent(columnName(table, key)) + ' = ?';
      })
      .join(', ');

  const updateBuilder = (table) => {
    const state = { table, set: null, where: null };
    const builder = {
      set: (values) => ((state.set = values), builder),
      where: (...exprs) => ((state.where = wrapAll('AND', exprs)), builder),
      run: () => {
        const params = [];
        let text = 'UPDATE ' + quoteIdent(table.__table) + ' SET ' + buildAssignments(table, state.set, params);
        if (state.where) {
          text += ' WHERE ' + state.where.sql;
          params.push(...state.where.params);
        }
        return hostDb('run', text, params);
      },
    };
    return builder;
  };

  const deleteBuilder = (table) => {
    const state = { table, where: null };
    const builder = {
      where: (...exprs) => ((state.where = wrapAll('AND', exprs)), builder),
      run: () => {
        let text = 'DELETE FROM ' + quoteIdent(table.__table);
        const params = [];
        if (state.where) {
          text += ' WHERE ' + state.where.sql;
          params.push(...state.where.params);
        }
        return hostDb('run', text, params);
      },
    };
    return builder;
  };

  const rawSQL = (input) => (isFrag(input) ? { sql: input.sql, params: [...input.params] } : { sql: String(input), params: [] });
  const expandNamed = (sql, obj) => {
    const params = [];
    const text = sql.replace(/[:@$][A-Za-z_][A-Za-z0-9_]*/g, (token) => {
      params.push(Object.prototype.hasOwnProperty.call(obj, token) ? obj[token] : null);
      return '?';
    });
    return { sql: text, params };
  };
  const mergeArgs = (base, extra) => {
    if (extra === undefined) return base;
    if (Array.isArray(extra)) return { sql: base.sql, params: base.params.concat(extra) };
    if (extra && typeof extra === 'object') return expandNamed(base.sql, extra);
    return { sql: base.sql, params: base.params.concat([extra]) };
  };
  const dbRoot = {
    select: (projection) => selectBuilder(projection),
    insert: (table) => insertBuilder(table),
    update: (table) => updateBuilder(table),
    delete: (table) => deleteBuilder(table),
    $count: async (table, where) => {
      let text = 'SELECT count(*) AS ' + quoteIdent('count') + ' FROM ' + quoteIdent(table.__table);
      const params = [];
      if (where) {
        const w = operand(where);
        text += ' WHERE ' + w.sql;
        params.push(...w.params);
      }
      const row = await hostDb('get', text, params);
      return row ? Number(row.count) : 0;
    },
    run: (input, extra) => {
      const b = mergeArgs(rawSQL(input), extra);
      return hostDb('run', b.sql, b.params);
    },
    all: (input, extra) => {
      const b = mergeArgs(rawSQL(input), extra);
      return hostDb('all', b.sql, b.params);
    },
    get: (input, extra) => {
      const b = mergeArgs(rawSQL(input), extra);
      return hostDb('get', b.sql, b.params);
    },
    values: (input, extra) => {
      const b = mergeArgs(rawSQL(input), extra);
      return hostDb('values', b.sql, b.params);
    },
  };

  const dbModule = {
    table: tableBuilder,
    text: columnFactory,
    integer: columnFactory,
    real: columnFactory,
    float: columnFactory,
    numeric: columnFactory,
    blob: columnFactory,
    boolean: columnFactory,
    json: columnFactory,
    sql: sqlTag,
    index: constraintBuilder,
    unique: constraintBuilder,
    uniqueIndex: constraintBuilder,
    check: () => constraintBuilder(),
    eq: (a, b) => compare('=', a, b),
    ne: (a, b) => compare('<>', a, b),
    gt: (a, b) => compare('>', a, b),
    gte: (a, b) => compare('>=', a, b),
    lt: (a, b) => compare('<', a, b),
    lte: (a, b) => compare('<=', a, b),
    like: (a, b) => compare('LIKE', a, b),
    notLike: (a, b) => compare('NOT LIKE', a, b),
    isNull: (a) => {
      const o = operand(a);
      return frag('(' + o.sql + ' IS NULL)', o.params);
    },
    isNotNull: (a) => {
      const o = operand(a);
      return frag('(' + o.sql + ' IS NOT NULL)', o.params);
    },
    and: (...exprs) => wrapAll('AND', exprs),
    or: (...exprs) => wrapAll('OR', exprs),
    not: (expr) => {
      const o = operand(expr);
      return frag('(NOT ' + o.sql + ')', o.params);
    },
    between: (a, lo, hi) => {
      const o = operand(a);
      return frag('(' + o.sql + ' BETWEEN ? AND ?)', [...o.params, encode(lo), encode(hi)]);
    },
    notBetween: (a, lo, hi) => {
      const o = operand(a);
      return frag('(' + o.sql + ' NOT BETWEEN ? AND ?)', [...o.params, encode(lo), encode(hi)]);
    },
    inArray: (a, list) => {
      const o = operand(a);
      const items = Array.isArray(list) ? list : [];
      return frag('(' + o.sql + ' IN (' + items.map(() => '?').join(', ') + '))', [...o.params, ...items.map((v) => encode(v))]);
    },
    notInArray: (a, list) => {
      const o = operand(a);
      const items = Array.isArray(list) ? list : [];
      return frag('(' + o.sql + ' NOT IN (' + items.map(() => '?').join(', ') + '))', [...o.params, ...items.map((v) => encode(v))]);
    },
    count: () => frag('count(*)'),
    sum: (c) => {
      const o = operand(c);
      return frag('sum(' + o.sql + ')', o.params);
    },
    avg: (c) => {
      const o = operand(c);
      return frag('avg(' + o.sql + ')', o.params);
    },
    min: (c) => {
      const o = operand(c);
      return frag('min(' + o.sql + ')', o.params);
    },
    max: (c) => {
      const o = operand(c);
      return frag('max(' + o.sql + ')', o.params);
    },
    asc: orderOf('ASC'),
    desc: orderOf('DESC'),
  };

  class InputFile {
    constructor(bytes, filename, options) {
      this.bytes = bytes;
      this.filename = filename;
      this.type = (options && options.type) || 'application/octet-stream';
    }
  }
  class BotApiError extends Error {
    constructor(message, code, method, parameters) {
      super(message);
      this.name = 'BotApiError';
      this.code = code;
      this.method = method;
      this.parameters = parameters || {};
    }
  }
  class EndpointError extends Error {
    constructor(message, parameters) {
      super(message);
      this.name = 'EndpointError';
      this.parameters = parameters || {};
    }
  }

  const sdk = { api, db: dbRoot, fetch: fetchShim, console: consoleShim, InputFile, BotApiError, EndpointError };
  const modules = {
    sdk: sdk,
    'sdk/api': { api },
    'sdk/fetch': { fetch: fetchShim },
    'sdk/db': dbModule,
  };
  const requireShim = (name) => {
    if (Object.prototype.hasOwnProperty.call(modules, name)) return modules[name];
    throw new Error("Cannot find module '" + name + "'");
  };

  const module = { exports: {} };
  const run = new Function('require', 'module', 'exports', 'console', __bundle);
  run(requireShim, module, module.exports, consoleShim);

  let handler = module.exports;
  if (handler && typeof handler.default === 'function') {
    handler = handler.default;
  } else if (handler && typeof handler === 'object' && '__esModule' in handler) {
    handler = handler.default;
  }
  if (typeof handler !== 'function') {
    throw new Error('module has no default export function');
  }
  return handler(__args, __ctx || {});
}

// schemaFactory is serialized and evaluated inside an isolate. It defines just
// enough of sdk/db to load schema.js and collect the declared tables.
function schemaFactory() {
  const tables = [];
  const frag = (sql, params) => ({ __fragment: true, sql, params: params || [] });
  const isFrag = (value) => value && typeof value === 'object' && value.__fragment === true;
  const sqlTag = (strings, ...values) => {
    const parts = Array.isArray(strings) ? strings : strings.raw;
    let text = parts[0];
    const params = [];
    for (let i = 0; i < values.length; i++) {
      const value = values[i];
      if (isFrag(value)) {
        text += value.sql;
        params.push(...value.params);
      } else {
        text += '?';
        params.push(value);
      }
      text += parts[i + 1];
    }
    return frag(text, params);
  };
  const columnFactory = (type, baseMode) => (name, options) => {
    const opts = Object.assign({}, options || {});
    if (baseMode && !opts.mode) opts.mode = baseMode;
    const descriptor = { name: name, type: type, mode: opts.mode || '' };
    const column = { __column: descriptor };
    column.primaryKey = (o) => {
      descriptor.primaryKey = true;
      if (o && o.autoIncrement) descriptor.autoIncrement = true;
      return column;
    };
    column.notNull = () => {
      descriptor.notNull = true;
      return column;
    };
    column.unique = () => {
      descriptor.unique = true;
      return column;
    };
    column.default = (value) => {
      descriptor.default = isFrag(value) ? { sql: value.sql, params: value.params } : value;
      return column;
    };
    column.references = () => {
      throw new Error('foreign keys are not supported');
    };
    column.deprecated = () => {
      descriptor.deprecated = true;
      return column;
    };
    column.generatedAlwaysAs = () => column;
    return column;
  };
  const constraintBuilder = () => {
    const c = {};
    c.on = () => c;
    c.where = () => c;
    return c;
  };
  const noop = () => ({});
  const tableBuilder = (name, columns, extras) => {
    const descriptor = { name: name, columns: Object.keys(columns).map((k) => columns[k].__column), deprecated: false };
    const t = { __table: name };
    for (const key of Object.keys(columns)) t[key] = columns[key];
    t.deprecated = () => {
      descriptor.deprecated = true;
      return t;
    };
    t.strict = () => t;
    t.withoutRowid = () => t;
    if (typeof extras === 'function') extras(t);
    tables.push(descriptor);
    return t;
  };
  const dbModuleBase = {
    table: tableBuilder,
    text: columnFactory('TEXT'),
    integer: columnFactory('INTEGER'),
    real: columnFactory('REAL'),
    float: columnFactory('REAL'),
    numeric: columnFactory('NUMERIC'),
    blob: columnFactory('BLOB'),
    boolean: columnFactory('INTEGER', 'boolean'),
    json: columnFactory('TEXT', 'json'),
    sql: sqlTag,
    index: constraintBuilder,
    unique: constraintBuilder,
    uniqueIndex: constraintBuilder,
    check: () => constraintBuilder(),
    eq: noop, ne: noop, gt: noop, gte: noop, lt: noop, lte: noop,
    like: noop, notLike: noop, isNull: noop, isNotNull: noop,
    and: noop, or: noop, not: noop, between: noop, notBetween: noop,
    inArray: noop, notInArray: noop, count: noop, sum: noop, avg: noop,
    min: noop, max: noop, asc: noop, desc: noop,
  };
  const dbModule = new Proxy(dbModuleBase, {
    get: (target, key) => (key in target ? target[key] : noop),
  });
  const sdk = new Proxy({ db: {} }, { get: (target, key) => (key in target ? target[key] : noop) });
  const modules = { sdk: sdk, 'sdk/db': dbModule, 'sdk/api': {}, 'sdk/fetch': {} };
  const requireShim = (name) => {
    if (Object.prototype.hasOwnProperty.call(modules, name)) return modules[name];
    throw new Error("Cannot find module '" + name + "'");
  };
  const module = { exports: {} };
  const run = new Function('require', 'module', 'exports', globalThis.__bundle || '');
  run(requireShim, module, module.exports);
  return { tables: tables };
}

async function handleSchema(msg) {
  const isolate = new ivm.Isolate({ memoryLimit: msg.memory_mb > 0 ? msg.memory_mb : 64 });
  let ok = true;
  let descriptor = { tables: [] };
  let error;
  try {
    const context = await isolate.createContext();
    await context.global.set('global', context.global.derefInto());
    await context.global.set('__bundle', new ivm.ExternalCopy(String(msg.bundle || '')).copyInto());
    const script = '(' + schemaFactory.toString() + ')()';
    descriptor = await context.eval(script, { copy: true, timeout: msg.timeout_ms > 0 ? msg.timeout_ms : 5000 });
  } catch (err) {
    ok = false;
    error = { message: String((err && err.message) || err) };
  } finally {
    isolate.dispose();
  }
  writeLine({ id: msg.id, type: 'schema', ok: ok, tables: ok && descriptor ? descriptor.tables : [], error: ok ? undefined : error });
}

async function handleRun(msg) {
  const started = Date.now();
  const logs = [];
  // Bound console output: per-entry length, entry count and total bytes, so a
  // handler that logs in a loop cannot grow the Node heap outside the isolate.
  const MAX_LOG_ENTRIES = 200;
  const MAX_LOG_BYTES = 64 * 1024;
  let logBytes = 0;
  let logTruncated = false;
  currentRunId = msg.id;
  const memoryMb = msg.memory_mb > 0 ? msg.memory_mb : 128;
  const timeoutMs = msg.timeout_ms > 0 ? msg.timeout_ms : 5000;
  const isolate = new ivm.Isolate({ memoryLimit: memoryMb });
  let ok = true;
  let result;
  let error;
  try {
    const context = await isolate.createContext();
    const jail = context.global;
    await jail.set('global', jail.derefInto());
    // Use ivm.Callback so the isolate receives plain functions (arguments and
    // return values are copied). Never expose Reference/ExternalCopy objects to
    // handler code: isolated-vm documents them as a trivial escape springboard.
    await jail.set('__log', new ivm.Callback((level, text) => {
      if (logs.length >= MAX_LOG_ENTRIES || logBytes >= MAX_LOG_BYTES) {
        logTruncated = true;
        return;
      }
      const s = text === undefined ? 'undefined' : String(text);
      const clipped = s.length > 4096 ? s.slice(0, 4096) : s;
      logBytes += clipped.length;
      const entry = { _: level, t: (Date.now() - started) / 1000 };
      if (s.length > 4096) entry.M = clipped;
      else entry.m = clipped;
      logs.push(entry);
    }, { sync: true }));
    Atomics.store(hostSignalInt, 0, 0);
    completedHostCalls.clear();
    await jail.set('__hostSignal', new ivm.ExternalCopy(hostSignal).copyInto());
    await jail.set('__hostStart', new ivm.Callback((name, payloadJson) => {
      let payload = null;
      try {
        payload = payloadJson ? JSON.parse(payloadJson) : null;
      } catch {
        payload = null;
      }
      const token = ++callSeq;
      hostCall(name, payload).then(
        (value) => {
          completedHostCalls.set(token, 'V' + JSON.stringify(value === undefined ? null : value));
        },
        (err) => {
          completedHostCalls.set(token, 'E' + String((err && err.message) || err));
        },
      ).finally(() => {
        Atomics.store(hostSignalInt, 0, 1);
        Atomics.notify(hostSignalInt, 0);
      });
      return token;
    }, { async: true }));
    await jail.set('__hostResult', new ivm.Callback((token) => {
      const result = completedHostCalls.get(token);
      completedHostCalls.delete(token);
      return result;
    }, { async: true }));
    await jail.set('__args', new ivm.ExternalCopy(msg.args === undefined ? null : msg.args).copyInto());
    await jail.set('__ctx', new ivm.ExternalCopy(msg.ctx === undefined ? null : msg.ctx).copyInto());
    await jail.set('__bundle', new ivm.ExternalCopy(String(msg.bundle || '')).copyInto());

    const script = '(' + bootstrapFactory.toString() + ')()';
    result = await context.eval(script, { promise: true, copy: true, timeout: timeoutMs });
  } catch (err) {
    ok = false;
    error = { message: String((err && err.message) || err) };
  } finally {
    isolate.dispose();
    currentRunId = null;
    for (const pending of pendingHostCalls.values()) pending.reject(new Error('run ended'));
    pendingHostCalls.clear();
    completedHostCalls.clear();
  }
  if (logTruncated) {
    logs.push({ _: 'wrn', t: (Date.now() - started) / 1000, m: '[console output truncated]' });
  }
  writeLine({
    id: msg.id,
    ok,
    log: logs,
    result: ok && result !== undefined ? result : null,
    error: ok ? undefined : error,
    time: (Date.now() - started) / 1000,
  });
}
