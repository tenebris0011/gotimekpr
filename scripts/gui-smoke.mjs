// Drives the GUI in Chrome on Linux against a real systemd user service.
// Usage: node gui-smoke.mjs <path to gotimekpr>
// It installs the service and changes limits, so only run it on a throwaway machine.
import { spawn, execFileSync } from "node:child_process";
import { chromium } from "playwright-core";

const bin = process.argv[2];
const cli = (...args) => execFileSync(bin, args, { encoding: "utf8" });
const expect = (text, part) => {
  if (!text.includes(part)) throw new Error(`expected ${JSON.stringify(part)} in:\n${text}`);
};

const gui = spawn(bin, ["gui", "--no-open"], { stdio: ["ignore", "pipe", "inherit"] });
const closed = new Promise((resolve) => gui.once("exit", resolve));
const browser = await chromium.launch({ channel: "chrome" });
try {
  const url = await new Promise((resolve, reject) => {
    let out = "";
    gui.stdout.on("data", (chunk) => {
      out += chunk;
      const match = out.match(/(http:\S+)\n/);
      if (match) resolve(match[1]);
    });
    gui.once("exit", () => reject(new Error("the GUI exited early")));
  });

  const page = await browser.newPage({ viewport: { width: 1200, height: 1100 } });
  page.on("dialog", (dialog) => dialog.accept());
  page.on("pageerror", (err) => { console.error(err); process.exitCode = 1; });
  const see = (selector, text) => page.locator(selector).filter({ hasText: text }).waitFor();
  await page.goto(url);

  await see("#service-state", "not installed");
  await page.click("#install");
  await see("#service-state", /^running$/);

  // Before any limit is set, so that the daemon has nothing to enforce.
  await page.check("[name=noLogout]");
  await page.check("[name=debug]");
  await page.click("#options button");
  await see("#message", "Daemon options saved");
  const env = execFileSync("systemctl", ["--user", "show", "gotimekpr.service", "-p", "Environment"], { encoding: "utf8" });
  expect(env, "GOTIMEKPR_NO_LOGOUT=true");
  expect(env, "GOTIMEKPR_DEBUG=true");

  await page.click("#today-set button");
  await see("#usage", "Limit 2 h");
  await page.click("#today-add button");
  await see("#usage", "Limit 2 h 30 min");
  expect(cli("limits", "today"), "2h30m0s");

  await page.click("[data-days='6,0']");
  await page.click("#week-save");
  await see("#message", "Weekly limits saved");
  expect(cli("limits", "week"), "Sunday     | 2h0m0s");

  await page.click("#hours [data-days='6,0']");
  await page.fill("#hours [name=start]", "09:00");
  await page.fill("#hours [name=end]", "21:30");
  await page.click("#hours-save");
  await see("#message", "Allowed hours saved");
  const hours = cli("hours");
  expect(hours, "Sunday     | 9:00 AM - 9:30 PM");
  expect(hours, "Monday     | any time");

  // The debug line proves that the daemon runs, tracks time and got its options.
  await page.check("[name=follow]");
  await page.click("#logs-show");
  await see("#log-output", "current usage");
  await page.click("#logs-stop");

  await page.screenshot({ path: "gui.png", fullPage: true });

  await page.click("[data-action=stop]");
  await see("#service-state", "stopped");
  await page.click("[data-action=start]");
  await see("#service-state", /^running$/);

  await page.click("#quit");
  await see("#message", "gotimekpr has closed");
  if (await closed !== 0) throw new Error("the GUI did not exit cleanly");
  console.log("GUI smoke test passed");
} finally {
  await browser.close();
  gui.kill();
}
