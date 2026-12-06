// tgcloud serverless runtime worker.
//
// One Node process runs modules in isolated V8 isolates. Protocol: newline
// delimited JSON on stdin/stdout. Go sends a "run" message; the worker sends
// "hostcall" messages for sdk.api/fetch/db and expects "hostresult" replies, then
// a final "result" message. Console output is captured inside the isolate.
//
// The isolate receives the module as a pre-bundled CommonJS string (produced by
// the Go esbuild bundler), so no npm resolution happens here.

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
});

// bootstrapFactory is serialized and evaluated inside the isolate. It builds the
// SDK shim and executes the bundle (received as the global __bundle).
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
    __log.applySync(undefined, [level, parts.map(stringify).join(' ')]);
  };
  const consoleShim = {
    log: (...a) => log('log', ...a),
    info: (...a) => log('inf', ...a),
    warn: (...a) => log('wrn', ...a),
    error: (...a) => log('err', ...a),
    debug: (...a) => log('dbg', ...a),
  };
  const callHost = async (name, payload) => {
    const out = await __host.apply(undefined, [name, JSON.stringify(payload === undefined ? null : payload)], {
      arguments: { copy: true },
      result: { promise: true, copy: true },
    });
    return out ? JSON.parse(out) : null;
  };
  const api = new Proxy({}, {
    get: (_t, method) => (params) => callHost('api', { method: String(method), params: params === undefined ? null : params }),
  });
  const fetchShim = (url, init) => callHost('fetch', { url: String(url), init: init || {} });
  const db = new Proxy({}, {
    get: (_t, key) => (...args) => callHost('db', { op: String(key), args }),
  });

  const asList = (strings) => (Array.isArray(strings) ? strings : strings.raw || [String(strings)]);
  const sql = (strings, ...values) => ({ __sql: true, text: asList(strings).join('?'), values });
  sql.raw = (text) => ({ __sql: true, text, values: [] });
  const columnFactory = (name, opts) => {
    const column = { __column: { name, options: opts || {} } };
    const self = () => column;
    column.primaryKey = self;
    column.notNull = self;
    column.unique = self;
    column.default = self;
    column.references = () => {
      throw new Error('foreign keys are not supported');
    };
    return column;
  };
  const noop = () => ({});
  const dbShim = {
    sql,
    table: (name, columns) => Object.assign({ __table: name }, columns),
    text: columnFactory,
    integer: columnFactory,
    real: columnFactory,
    float: columnFactory,
    numeric: columnFactory,
    blob: columnFactory,
    boolean: columnFactory,
    json: columnFactory,
    index: noop, unique: noop, uniqueIndex: noop, check: noop,
    eq: noop, ne: noop, gt: noop, gte: noop, lt: noop, lte: noop,
    like: noop, notLike: noop, isNull: noop, isNotNull: noop,
    and: noop, or: noop, not: noop, between: noop, notBetween: noop,
    inArray: noop, notInArray: noop, count: noop, sum: noop, avg: noop,
    min: noop, max: noop, asc: noop, desc: noop,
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

  const sdk = { api, db, fetch: fetchShim, console: consoleShim, InputFile, BotApiError, EndpointError };
  const modules = {
    'sdk': sdk,
    'sdk/api': { api },
    'sdk/fetch': { fetch: fetchShim },
    'sdk/db': dbShim,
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

async function handleRun(msg) {
  const started = Date.now();
  const logs = [];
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
    await jail.set('__log', new ivm.Reference((level, text) => {
      const entry = { _: level, t: (Date.now() - started) / 1000 };
      const s = text === undefined ? 'undefined' : String(text);
      if (s.length > 4096) entry.M = s.slice(0, 4096);
      else entry.m = s;
      logs.push(entry);
    }));
    await jail.set('__host', new ivm.Reference((name, payloadJson) => {
      let payload = null;
      try {
        payload = payloadJson ? JSON.parse(payloadJson) : null;
      } catch {
        payload = null;
      }
      return hostCall(name, payload).then((value) => JSON.stringify(value === undefined ? null : value));
    }));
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
