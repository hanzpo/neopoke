import { fmtClock } from "../lib/time.ts";

/** Something neo posted into a room on its own initiative: a reminder, a deadline
 *  change, an urgent email, an operator alert. */
export interface Notice {
  at: number;
  text: string;
}

/** Holds what the scheduler posted into a room until the manager's next turn.
 *
 *  Recipes post directly to Matrix, so without this the manager cannot see its own
 *  reminders. Hanz answers one of them ("it is not due in 25 min") and the manager,
 *  having never seen it, has to ask him which message he means. */
export class NoticeQueue {
  private byRoom = new Map<string, Notice[]>();
  private keep: number;

  constructor(keep = 8) {
    this.keep = keep;
  }

  push(roomId: string, text: string, at = Date.now()): void {
    const queue = this.byRoom.get(roomId) ?? [];
    queue.push({ at, text });
    this.byRoom.set(roomId, queue.slice(-this.keep));
  }

  pending(roomId: string): Notice[] {
    return this.byRoom.get(roomId) ?? [];
  }

  /** When neo last posted into this room on its own, or 0. */
  lastAt(roomId: string): number {
    const queue = this.byRoom.get(roomId) ?? [];
    return queue.length ? queue[queue.length - 1]!.at : 0;
  }

  /** Render the notices for the manager's prompt and forget them: they are context for
   *  the turn that follows them, not a standing part of the conversation. */
  take(roomId: string): string {
    const queue = this.byRoom.get(roomId) ?? [];
    if (!queue.length) return "";
    this.byRoom.set(roomId, []);
    const lines = queue.map((n) => `- ${fmtClock(new Date(n.at))}: ${n.text.replace(/\s+/g, " ").slice(0, 300)}`);
    return [
      "[neo posted these into this room since your last message. They came from scheduled jobs, not from you,",
      "but Hanz sees them as coming from you. If he refers to one, this is what he means.]",
      ...lines,
      "[/posted]",
    ].join("\n");
  }
}
