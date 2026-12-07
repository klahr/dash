// Which copy of a task the board keeps: the newer one by the server's
// revision (a task's rev, which rises with every change of it).

// staleTodo reports whether copy t of a task is older than cur, the board's
// copy: a save's slow reply, or a list read before a todo.updated event,
// mustn't put back what that event replaced. Copies without a rev (an older
// server) are never stale.
export const staleTodo = (cur, t) => typeof cur?.rev === "number" && typeof t?.rev === "number" && t.rev < cur.rev;

// TodoMap is the board's tasks by id. set keeps the newer copy of a task
// (staleTodo), whatever wrote it: an event, a save's reply, a list.
export class TodoMap extends Map {
  set(id, t) {
    return staleTodo(this.get(id), t) ? this : super.set(id, t);
  }

  // keepNewer keeps, of prev's copies (the board's before a reload), those
  // of tasks in this map that are newer than the reload's.
  keepNewer(prev) {
    for (const [id, t] of prev || []) if (this.has(id)) this.set(id, t);
    return this;
  }
}
