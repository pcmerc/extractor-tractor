// The guitar track as a whole, as what sounds in the middle and at the sides, or as
// lead and rhythm. The first two come with the song. The third comes from Music.AI,
// an outside service that users pay themselves, and only if they ask for it.
import { api, h } from "./dom.js";

export const splits = { sides: ["guitar-middle", "guitar-sides"], lead: ["guitar-lead", "guitar-rhythm"] };

// Which split a track belongs to, "" for the whole guitar and null for all others.
export function splitOf(name) {
  if (name === "guitar") return "";
  return Object.keys(splits).find((split) => splits[split].includes(name)) ?? null;
}

// Whether a track is not on the page while the guitar is shown in this way.
export const isOff = (name, split) => ![null, split].includes(splitOf(name));

// What a song offers, "" always being the first.
export const offered = (parts) => ["", ...Object.keys(splits).filter((split) => splits[split].every((name) => parts.some((part) => part.name === name)))];

// What to tell about the guitar track. `service` is whether this user can send it to
// Music.AI.
export function splitNote(job, split, service) {
  if (split === "sides") return "The lead is often in the middle and the rhythm at the sides. Check by ear: it differs between recordings.";
  if (split === "lead") return "Told apart by Music.AI. What doesn't fit either may be missing.";
  if (offered(job.parts ?? []).length > 1) return "";
  if (job.unsplit === "narrow") return `All of the guitar sounds from the same place in this recording, so it can't be split here.${service ? " Music.AI may be able to." : ""}`;
  return job.outdated ? "Update this song to split the guitar." : "This guitar track isn't split.";
}

export const dollars = (seconds, perMinute) => `$${Math.max(0.01, (seconds / 60) * perMinute).toFixed(2)}`;

const stages = { sending: "Sending the guitar track to Music.AI", splitting: "Waiting for Music.AI", receiving: "Receiving lead and rhythm" };
export const stageText = (lead) => `${stages[lead.stage] ?? "Waiting for its turn"}\u2026`;

// Asks for what Music.AI needs, says what will happen, and starts it. Resolves to
// what the server says about it, or to null when the user gives up.
export function leadDialog(job, perMinute) {
  return new Promise((resolve) => {
    let started = null;
    const problem = h("p", { class: "problem", role: "alert" });
    const body = h("div", {});
    const dialog = h("dialog", { class: "outside", onclose: () => (resolve(started), dialog.remove()) },
      h("h2", {}, "Lead and rhythm guitar with Music.AI"),
      h("p", {}, "Music.AI is a paid service outside this server. Its AI is made for telling lead from rhythm guitar, also when both sound from the same place."),
      h("p", {}, "Only the guitar track of this song is sent there, without the title. Everything else stays here."),
      body, problem);
    const cancel = () => h("button", { type: "button", class: "quiet", onclick: () => dialog.close() }, "Cancel");

    // Runs one request, with the buttons off meanwhile.
    async function run(action) {
      problem.textContent = "";
      body.inert = true;
      try {
        await action();
      } catch (error) {
        problem.textContent = error.message;
        if (error.code === "music_ai_key" || error.code === "no_key") askKey();
      }
      body.inert = false;
    }

    function askKey() {
      const key = h("input", { type: "password", required: true, maxlength: "300", autocomplete: "off", spellcheck: "false" });
      body.replaceChildren(h("form", { onsubmit: (event) => {
        event.preventDefault();
        run(async () => choose((await api("PUT", "/api/musicai/key", { key: key.value.trim() })).workflows));
      } },
        h("ol", {},
          h("li", {}, "Make an account at ", h("a", { href: "https://music.ai/", target: "_blank", rel: "noopener noreferrer" }, "music.ai"), " and buy credit there."),
          h("li", {}, "Make a workflow there with the module \u201cGuitar Parts\u201d. Name its outputs \u201clead\u201d and \u201crhythm\u201d."),
          h("li", {}, "Create an API key in your dashboard there, and enter it here.")),
        h("label", { class: "field" }, h("span", {}, "Your API key for Music.AI"), key),
        h("small", {}, "The key stays in this browser, encrypted, for 30 days or until you sign out. This server uses it only for what you start, and never stores it."),
        h("div", { class: "actions" }, cancel(), h("button", { class: "main" }, "Use this key"))));
      key.focus();
    }

    function choose(workflows) {
      const forget = h("button", { type: "button", class: "link", onclick: () => run(async () => {
        await api("DELETE", "/api/musicai/key");
        askKey();
      }) }, "Forget my key");
      if (!workflows.length) {
        body.replaceChildren(h("p", {}, "Your key works, but there is no workflow yet. Make one at Music.AI with the module \u201cGuitar Parts\u201d, and name its outputs \u201clead\u201d and \u201crhythm\u201d."),
          h("div", { class: "actions" }, forget, cancel(), h("button", { type: "button", class: "main", onclick: load }, "Look again")));
        return;
      }
      const workflow = h("select", {}, ...workflows.map((one) => h("option", { value: one.slug }, one.name || one.slug)));
      body.replaceChildren(h("form", { onsubmit: (event) => {
        event.preventDefault();
        run(async () => {
          started = await api("POST", `/api/musicai/songs/${job.id}`, { workflow: workflow.value });
          dialog.close();
        });
      } },
        h("label", { class: "field" }, h("span", {}, "Your workflow for guitars"), workflow),
        h("p", {}, `Music.AI charges your account about ${dollars(job.seconds, perMinute)} for this song, at the price of December 2026.`),
        h("div", { class: "actions" }, forget, cancel(), h("button", { class: "main" }, "Send the guitar track"))));
    }

    const load = () => run(async () => {
      const { key, workflows } = await api("GET", "/api/musicai");
      if (key) choose(workflows);
      else askKey();
    });
    body.append(h("p", { class: "soft" }, "Loading\u2026"), h("div", { class: "actions" }, cancel()));
    document.body.append(dialog);
    dialog.showModal();
    load();
  });
}
