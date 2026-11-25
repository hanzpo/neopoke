// Walks the board in demo mode the way a person would, at a phone and a laptop width:
// every view, the shortcuts, Escape closing one layer at a time. Fails on a console
// error, a page wider than the screen, or a key that does the wrong thing, and saves a
// screenshot of each step to look over before calling UI work done.
//
//   pnpm --filter @neopoke/board walk            # starts vite itself
//   BOARD_URL=http://localhost:5173 pnpm ... walk
import { spawn } from "node:child_process";
import { mkdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";

const boardDir = join(dirname(fileURLToPath(import.meta.url)), "..");
const out = process.env.WALK_OUT ?? join(tmpdir(), `board-walk-${Date.now()}`);
mkdirSync(out, { recursive: true });

let server;
const stopServer = () => {
  if (!server || server.killed) return;
  const pid = server.pid;
  server = undefined;
  if (pid) {
    try {
      process.kill(-pid, "SIGTERM");
    } catch {
      try {
        process.kill(pid, "SIGTERM");
      } catch {}
    }
  }
};

const onSignal = (sig) => {
  stopServer();
  process.exit(sig === "SIGINT" ? 130 : 143);
};
process.on("SIGINT", () => onSignal("SIGINT"));
process.on("SIGTERM", () => onSignal("SIGTERM"));
process.on("exit", stopServer);

let browser;
const failures = [];

try {
  let base = process.env.BOARD_URL;
  if (!base) {
    const port = 5300 + Math.floor(Math.random() * 500);
    const viteBin = join(boardDir, "node_modules/vite/bin/vite.js");
    server = spawn(process.execPath, [viteBin, "--port", String(port), "--strictPort"], {
      cwd: boardDir,
      stdio: "ignore",
      detached: true,
    });
    base = `http://localhost:${port}`;
    let ready = false;
    for (let i = 0; i < 60; i++) {
      if (
        await fetch(base).then(
          () => true,
          () => false,
        )
      ) {
        ready = true;
        break;
      }
      await new Promise((r) => setTimeout(r, 250));
    }
    if (!ready) throw new Error(`Vite dev server did not start on ${base}`);
  }

  browser = await chromium.launch();

  for (const [label, width, height] of [
    ["phone", 390, 844],
    ["laptop", 1280, 800],
  ]) {
    const page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: 2 });
    const errors = [];
    // A picture or font from elsewhere failing to load is the network, not the board.
    page.on(
      "console",
      (m) =>
        m.type() === "error" &&
        !(m.text().startsWith("Failed to load resource") && !m.location().url.startsWith(base)) &&
        errors.push(m.text()),
    );
    page.on("pageerror", (e) => errors.push(e.message));
    const open = async (query) => {
      await page.goto(`${base}/?demo${query}`);
      await page.waitForTimeout(900);
    };
    const gone = async (selector, what) => {
      await page.waitForTimeout(250);
      if (await page.$(selector)) throw new Error(`${what} is still open`);
    };
    const step = async (name, fn) => {
      try {
        await fn();
        const wide = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
        if (wide > 1) throw new Error(`the page is ${wide}px wider than the screen`);
        await page.screenshot({ path: join(out, `${label}-${name}.png`) });
      } catch (e) {
        failures.push(`${label} ${name}: ${e.message.split("\n")[0]}`);
      }
    };

    for (const view of ["home", "agents", "projects", "todos", "focus", "notes", "reader", "chat", "jobs", "browsers"]) {
      await step(view, () => open(`&view=${view}`));
    }
    await step("project-detail", () => open("&view=projects&project=hanzpo%2Fspendy"));
    await step("task", () => open("&task=71"));

    if (label === "laptop") {
      await step("new-todo-escape", async () => {
        await open("");
        await page.keyboard.press("n");
        await page.waitForSelector(".todo-input");
        await page.keyboard.type("draft");
        await page.keyboard.press("Escape");
        await gone(".todo-input", "the new to-do");
      });
      await step("palette-escape", async () => {
        await page.keyboard.press("Control+k");
        await page.waitForSelector(".palette-item");
        await page.keyboard.press("Escape");
        await gone(".palette-item", "the command palette");
      });
      await step("settings-escape", async () => {
        await page.keyboard.press("Control+,");
        await page.waitForSelector(".modal.settings");
        await page.keyboard.press("c");
        if (await page.$(".modal:not(.settings)")) throw new Error("a shortcut fired under the settings dialog");
        await page.keyboard.press("Escape");
        await gone(".modal.settings", "settings");
      });
      await step("rename-escape", async () => {
        await open("&view=todos");
        await page.dblclick(".group-title");
        await page.keyboard.type("x");
        await page.keyboard.press("Escape");
        await gone(".list-name-input", "the rename box");
      });
      await step("task-escape", async () => {
        await open("&task=71");
        await page.focus(".issue textarea");
        await page.keyboard.press("Escape");
        if (!(await page.$(".issue"))) throw new Error("Escape in the message box closed the task");
        await page.click(".issue-title");
        await page.keyboard.press("Escape");
        await gone(".issue", "the task");
      });
      await step("reader-keys", async () => {
        await open("&view=reader");
        await page.keyboard.press("j");
        await page.waitForSelector(".reader-frame");
        await page.keyboard.press("s");
        await page.waitForSelector(".reader-row.on svg");
        await page.keyboard.press("Escape");
        await gone(".reader-frame", "the item");
      });
      await step("reader-fetch", async () => {
        await open("&view=reader");
        await page.click(".reader-row:has-text('How to do great work')");
        const frame = page.frameLocator(".reader-frame");
        await frame.locator("p:has-text('long tail of small waits')").first().waitFor();
        await page.keyboard.press("Escape");
      });
      await step("note-read", async () => {
        await open("&view=notes&note=areas%2Fschool%2Fcs%20241.md");
        await page.waitForSelector(".cm-content");
        await page.click("button[aria-label='Read (⌘E)']");
        await page.waitForSelector(".note-md h1:has-text('CS 241')");
        await page.click(".note-md a:has-text('goals')");
        await page.waitForSelector(".note-md h1:has-text('Goals')");
      });
      await step("note-tasks", async () => {
        await open("&view=notes&note=to%20do.md");
        const task = page.locator(".note-md li:has-text('study for stat midterm') > .note-task");
        await task.click();
        await page.waitForSelector(".note-md li:has-text('study for stat midterm') > .note-task[aria-checked='true']");
        const box = await task.boundingBox();
        if (!box || box.height > 20) throw new Error(`task check is ${box?.height}px tall`);
      });
      await step("note-edit", async () => {
        await open("&view=notes&note=areas%2Fgoals.md");
        await page.waitForSelector(".note-md");
        await page.click("button[aria-label='Edit (⌘E)']");
        await page.waitForSelector(".cm-content:visible");
      });
      await step("reader-feeds", async () => {
        await open("&view=reader");
        await page.click(".tabs button:has-text('Feeds')");
        await page.waitForSelector(".reader-feed");
        await page.click(".tabs button:has-text('Unread')");
      });
      await step("focus-run", async () => {
        await open("&view=focus");
        await page.fill(".focus-goal", "Finish the CS 241 assignment");
        await page.keyboard.press("Enter");
        await page.keyboard.press(" ");
        await page.waitForSelector(".focus-dial.running");
        await page.waitForTimeout(1200);
        await page.click(".nav-item:has-text('Home')");
        await page.waitForSelector(".nav-item:has-text('Focus') .nav-badge");
        if (!/^\d+:\d\d · /.test(await page.title())) throw new Error(`title is "${await page.title()}"`);
        await page.click(".nav-item:has-text('Focus')");
        await page.keyboard.press(" ");
        await page.waitForSelector(".focus-dial.paused");
      });
      await step("focus-break", async () => {
        await open("&view=focus");
        await page.click(".view-head .tabs button:has-text('Break')");
        await page.waitForSelector(".focus-time:has-text('5:00')");
        await page.keyboard.press(" ");
        await page.waitForSelector(".focus-dial.break.running");
      });
      await step("jobs-keys", async () => {
        await open("&view=jobs");
        await page.keyboard.press("j");
        await page.waitForSelector(".job-pane");
        await page.keyboard.press("Escape");
        await gone(".job-pane", "the job");
      });
    }

    for (const e of errors) failures.push(`${label} console: ${e}`);
    await page.close();
  }
} finally {
  await browser?.close();
  stopServer();
}

console.log(`screenshots: ${out}`);
if (failures.length) {
  console.error(failures.map((f) => `✗ ${f}`).join("\n"));
  process.exit(1);
}
console.log("✓ every step passed");
