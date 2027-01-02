import { DurableObject } from 'cloudflare:workers';

export class Poll extends DurableObject {
  constructor(state, env) {
    super(state, env);
    this.sql = state.storage.sql;
    this.sql.exec('CREATE TABLE IF NOT EXISTS votes (id INTEGER PRIMARY KEY, count INTEGER NOT NULL)');
    this.sql.exec('INSERT OR IGNORE INTO votes VALUES (1, 0)');
  }
  read() {
    return this.sql.exec('SELECT count FROM votes WHERE id = 1').one().count;
  }
  cast() {
    return this.sql.exec('UPDATE votes SET count = count + 1 WHERE id = 1 RETURNING count').one().count;
  }
}

export default {
  async fetch(request, env) {
    const path = new URL(request.url).pathname;
    if (path === '/') return new Response('ready');
    if (!/^\/[0-9a-f-]{36}$/.test(path)) return new Response(null, { status: 404 });
    if (request.method !== 'POST' && request.method !== 'GET') return new Response(null, { status: 405 });
    const poll = env.POLLS.get(env.POLLS.idFromName(path.slice(1)));
    const value = request.method === 'POST' ? await poll.cast() : await poll.read();
    return Response.json({ value }, { headers: { 'Cache-Control': 'no-store' } });
  },
};
