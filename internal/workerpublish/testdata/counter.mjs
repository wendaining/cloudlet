import { DurableObject } from "cloudflare:workers";

export class Counter extends DurableObject {
  constructor(ctx, env) {
    super(ctx, env);
    this.sql = ctx.storage.sql;
    this.sql.exec(
      "CREATE TABLE IF NOT EXISTS counter (id INTEGER PRIMARY KEY, value INTEGER NOT NULL)",
    );
    this.sql.exec("INSERT OR IGNORE INTO counter VALUES (1, 0)");
  }

  increment() {
    return this.sql
      .exec("UPDATE counter SET value = value + 1 WHERE id = 1 RETURNING value")
      .one().value;
  }

  read() {
    return this.sql.exec("SELECT value FROM counter WHERE id = 1").one().value;
  }
}

export default {
  async fetch(request, env) {
    const key = new URL(request.url).pathname.slice(1);
    if (!key) return new Response("ready");
    const id = env.COUNTERS.idFromName(key);
    const counter = env.COUNTERS.get(id);
    const value =
      request.method === "POST"
        ? await counter.increment()
        : await counter.read();
    return Response.json({ id: id.toString(), value });
  },
};
