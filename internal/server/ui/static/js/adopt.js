import { ApiError } from "./api.js";
import { h, mount } from "./dom.js";
import { adoptionFailure, adoptionState } from "./loopmodel.js";
import { loopHash } from "./router.js";

async function ownerNamed(client, id) {
  try {
    const loop = await client.loop(id);
    return { id, name: loop.name };
  } catch (error) {
    if (error instanceof ApiError && error.kind === "unauthorized") throw error;
    return { id };
  }
}

/**
 * Finds out whether a revision may be offered for adoption on this instance: the loop that already owns it, taken from the revision read and named by one read of that loop, and whether loops are configured.
 * Any failure but a rejected token leaves the answer open, so the server's own refusal still applies.
 * @param client The API client.
 * @param revision The revision read of the process.
 */
export async function adoptionPlacement(client, revision) {
  const open = { unavailable: false, owner: null };
  if (!adoptionState(revision).allowed) return open;
  if (revision.loop) return { unavailable: false, owner: await ownerNamed(client, revision.loop) };
  try {
    await client.loops({ count: 1 });
    return open;
  } catch (error) {
    if (error instanceof ApiError && error.kind === "loops_unavailable") return { unavailable: true, owner: null };
    if (error instanceof ApiError && error.kind === "unauthorized") throw error;
    return open;
  }
}

function reasonOf(revision, placement) {
  const state = adoptionState(revision);
  if (!state.allowed) return h("span", { "data-adoption": "refused" }, state.reason);
  if (placement.unavailable) return h("span", { "data-adoption": "refused" }, "Loops are not configured on this instance, so this revision cannot become a loop.");
  if (placement.owner) return h("span", { "data-adoption": "owned" }, "Part of loop ", h("a", { href: loopHash(placement.owner.id) }, placement.owner.name || String(placement.owner.id)));
  return null;
}

/**
 * The adoption control of the process view. A compact control sits in the header: a reason where the revision cannot become a loop, otherwise a button.
 * The button opens an inline form below the header; Cancel and Escape close it and return focus to the button.
 * A created loop opens only while the view that asked is still on screen.
 * @param context The view dependencies.
 * @param context.client The API client.
 * @param context.fail Called with a failure that ends the view, such as a rejected token.
 * @param context.live Returns whether the view is still the one on screen; absent means always.
 * @param revision The revision read of the process.
 * @param placement The answer of adoptionPlacement.
 */
export function adoptionControl({ client, fail, live }, revision, placement = { unavailable: false, owner: null }) {
  const reason = reasonOf(revision, placement);
  if (reason) return { control: reason, panel: null };

  const alive = live || (() => true);
  const identity = revision.process;
  const name = h("input", { id: "adopt-name", type: "text", required: true, autocomplete: "off", "aria-describedby": "adopt-name-error" });
  const nameError = h("p", { class: "field-error", id: "adopt-name-error", role: "alert", hidden: true });
  const description = h("input", { id: "adopt-description", type: "text", autocomplete: "off" });
  const note = h("input", { id: "adopt-note", type: "text", autocomplete: "off" });
  name.value = identity.name || "";
  description.value = "";
  note.value = "";
  const failure = h("p", { class: "field-error", role: "alert", hidden: true });
  const submit = h("button", { type: "submit", class: "primary" }, "Create loop");
  let busy = false;
  let settled = false;

  function setError(target, text) {
    target.textContent = text;
    target.hidden = text === "";
  }

  function showRefusal(refusal) {
    mount(failure, h("span", {}, refusal.text), refusal.loop ? h("span", {}, " ", h("a", { href: loopHash(refusal.loop) }, `Open loop ${refusal.loop}`)) : null);
    failure.hidden = false;
  }

  const form = h(
    "form",
    {
      class: "adopt-form",
      hidden: true,
      "aria-label": "Create loop from this revision",
      onkeydown: (event) => {
        if (event.key === "Escape" && !busy) toggle(false);
      },
      onsubmit: async (event) => {
        event.preventDefault();
        if (busy || settled) return;
        const wanted = name.value.trim();
        setError(failure, "");
        if (wanted === "") {
          setError(nameError, "A loop needs a name.");
          name.focus();
          return;
        }
        setError(nameError, "");
        busy = true;
        submit.disabled = true;
        try {
          const created = await client.createLoop({ name: wanted, description: description.value, adopt: Number(identity.id), note: note.value.trim() });
          if (alive()) window.location.hash = loopHash(created.loop.id);
        } catch (error) {
          busy = false;
          submit.disabled = false;
          if (error instanceof ApiError && error.kind === "unauthorized") {
            fail(error);
            return;
          }
          const refusal = error instanceof ApiError ? adoptionFailure(error) : { field: "", text: "Unexpected failure." };
          if (error instanceof ApiError && (error.kind === "revision_in_loop" || error.kind === "operator_managed")) {
            settled = true;
            submit.disabled = true;
          }
          if (refusal.field === "name") {
            setError(nameError, refusal.text);
            name.focus();
          } else {
            showRefusal(refusal);
          }
        }
      },
    },
    h("label", { for: "adopt-name" }, "Loop name"),
    name,
    nameError,
    h("label", { for: "adopt-description" }, "Description"),
    description,
    h("label", { for: "adopt-note" }, "Note on the first revision"),
    note,
    failure,
    h("div", { class: "actions" }, submit, h("button", { type: "button", onclick: () => toggle(false) }, "Cancel")),
  );

  const opener = h("button", { type: "button", class: "compact", "aria-expanded": "false", onclick: () => toggle(form.hidden) }, "Create loop from this revision");

  function toggle(open) {
    form.hidden = !open;
    opener.setAttribute("aria-expanded", open ? "true" : "false");
    if (open) name.focus();
    else opener.focus();
  }

  return { control: opener, panel: form };
}
