import { ApiError } from "./api.js";
import { h } from "./dom.js";
import { adoptionFailure, adoptionState } from "./loopmodel.js";
import { loopHash } from "./router.js";

/**
 * The adoption control of the process view: nothing's offered for a revision that cannot become a loop, only the reason.
 * Otherwise a button opens an inline form that creates a loop from this revision. A created loop opens only while the view that asked is still on screen.
 * @param context The view dependencies.
 * @param context.client The API client.
 * @param context.fail Called with a failure that ends the view, such as a rejected token.
 * @param context.live Returns whether the view is still the one on screen; absent means always.
 * @param revision The revision read of the process.
 */
export function adoptionControl({ client, fail, live }, revision) {
  const state = adoptionState(revision);
  if (!state.allowed) return h("p", { class: "muted", "data-adoption": "refused" }, state.reason);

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

  function setError(target, text) {
    target.textContent = text;
    target.hidden = text === "";
  }

  const form = h(
    "form",
    {
      class: "adopt-form",
      hidden: true,
      "aria-label": "Create loop from this revision",
      onsubmit: async (event) => {
        event.preventDefault();
        if (busy) return;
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
          if (refusal.field === "name") {
            setError(nameError, refusal.text);
            name.focus();
          } else {
            setError(failure, refusal.text);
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

  const opener = h("button", { type: "button", "aria-expanded": "false", onclick: () => toggle(true) }, "Create loop from this revision");

  function toggle(open) {
    form.hidden = !open;
    opener.setAttribute("aria-expanded", open ? "true" : "false");
    if (open) name.focus();
    else opener.focus();
  }

  return h("div", { class: "adopt" }, opener, form);
}
