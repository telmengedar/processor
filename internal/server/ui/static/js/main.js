import { ApiError, createClient } from "./api.js";
import { mount } from "./dom.js";
import { createFlash, successNotice } from "./parts.js";
import { createDraftStore, armLeaveGuard } from "./draftstore.js";
import { createModeStore } from "./editmode.js";
import { editorView } from "./editor.js";
import { loopView, loopsView } from "./loops.js";
import { parseRoute } from "./router.js";
import { titleSetter } from "./title.js";
import { createTokenStore } from "./token.js";
import { runsView, runView } from "./runs.js";
import { errorView, processListView, processView, tokenView, unknownView } from "./views.js";

const app = document.getElementById("app");
const forget = document.getElementById("forget");

function sessionStore() {
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}

const tokenStore = createTokenStore(sessionStore());
const drafts = createDraftStore(sessionStore());
const flash = createFlash();
const mode = createModeStore(sessionStore());
armLeaveGuard(window, drafts);
const client = createClient({ fetch: window.fetch.bind(window), tokenStore });
let generation = 0;

function showToken(message) {
  forget.hidden = true;
  document.title = "Processor";
  mount(
    app,
    tokenView({
      message,
      onSubmit: async (token) => {
        await client.verify(token);
        render();
      },
    }),
  );
}

async function render() {
  generation += 1;
  const mine = generation;
  let cookie;
  try {
    cookie = await client.initialize();
  } catch (error) {
    if (mine !== generation) return;
    forget.hidden = true;
    mount(app, errorView(error, "session", render));
    app.focus({ preventScroll: true });
    return;
  }
  if (mine !== generation) return;
  if (!cookie && !tokenStore.get()) {
    showToken("");
    return;
  }
  forget.hidden = cookie;
  const route = parseRoute(window.location.hash);
  const current = () => mine === generation;
  const fail = (error) => {
    if (!current()) return;
    if (error instanceof ApiError && error.kind === "unauthorized" && !cookie) showToken("The token was rejected.");
    else if (error instanceof ApiError && error.kind === "unauthorized") mount(app, errorView(new ApiError("other", 401, "Local session expired", "Reload this page to reconnect."), "session"));
    else mount(app, errorView(error, ({ process: "process", run: "run", loop: "loop", edit: "loop" })[route.name] || "item", render));
  };
  const context = { client, fail, live: current, title: titleSetter(current, document), store: drafts, flash, mode };

  const waiting = route.name === "loop" ? flash.peek(route.id) : "";
  mount(app, waiting ? successNotice(waiting) : null, document.createTextNode("Loading…"));
  try {
    if (cookie) await client.catalogue();
    let view;
    switch (route.name) {
      case "loops":
        document.title = "Loops · Processor";
        view = await loopsView(context);
        break;
      case "loop":
        document.title = `Loop ${route.id} · Processor`;
        view = await loopView(context, route);
        break;
      case "create":
        document.title = "New process · Processor";
        view = await editorView(context, { ...route, id: 0 });
        break;
      case "edit":
        document.title = `Editing loop ${route.id} · Processor`;
        view = await editorView(context, route);
        break;
      case "processes":
        document.title = "Processes · Processor";
        view = await processListView(context);
        break;
      case "process":
        document.title = `Process ${route.id} · Processor`;
        view = await processView(context, route);
        break;
      case "runs":
        document.title = `${route.id ? `Runs of process ${route.id}` : "Runs"} · Processor`;
        view = await runsView(context, route);
        break;
      case "run":
        document.title = `Run ${route.runId} · Processor`;
        view = await runView(context, route);
        break;
      default:
        view = unknownView();
    }
    if (!current()) return;
    mount(app, view);
    app.focus({ preventScroll: true });
  } catch (error) {
    fail(error);
  }
}

forget.addEventListener("click", () => {
  tokenStore.forget();
  render();
});
window.addEventListener("hashchange", render);
render();
