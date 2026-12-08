import { ApiError, createClient } from "./api.js";
import { mount } from "./dom.js";
import { parseRoute } from "./router.js";
import { createTokenStore } from "./token.js";
import { errorView, laterView, processListView, processView, tokenView, unknownView } from "./views.js";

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
  if (!tokenStore.get()) {
    showToken("");
    return;
  }
  forget.hidden = false;
  const route = parseRoute(window.location.hash);
  const current = () => mine === generation;
  const fail = (error) => {
    if (!current()) return;
    if (error instanceof ApiError && error.kind === "unauthorized") showToken("The token was rejected.");
    else mount(app, errorView(error, route.name === "process" ? "process" : "item", render));
  };
  const context = { client, fail };

  mount(app, document.createTextNode("Loading…"));
  try {
    let view;
    switch (route.name) {
      case "processes":
        document.title = "Processes · Processor";
        view = await processListView(context);
        break;
      case "process":
        document.title = `Process ${route.id} · Processor`;
        view = await processView(context, route);
        break;
      case "runs":
      case "run":
        view = laterView();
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
