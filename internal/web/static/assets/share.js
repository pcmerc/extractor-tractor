// The dialog that creates and ends the link to a song.
import { api, h, notify } from "./dom.js";

// `changed` is called with whether the song is shared now.
export function shareDialog(job, mode, changed) {
  const who = mode === "anyone" ? "Anyone who has the link" : "Anyone with an account here who has the link";
  const text = h("p", {});
  const problem = h("p", { class: "problem", role: "alert" });
  const link = h("input", { type: "text", readOnly: true, "aria-label": "Link to this song", onfocus: () => link.select() });
  const copyButton = h("button", { class: "main", type: "button", onclick: copy }, "Copy");
  const linkRow = h("div", { class: "share-link" }, link, copyButton);
  const send = navigator.share && h("button", { type: "button", onclick: () => navigator.share({ title: job.title, url: link.value }).catch(() => {}) }, "Send…");
  const create = h("button", { class: "main", type: "button", onclick: () => run(makeLink) });
  const stop = h("button", { type: "button", onclick: () => run(stopSharing) }, "Stop sharing");
  const close = h("button", { class: "quiet", type: "button", onclick: () => dialog.close() }, "Close");
  const rights = h("small", {}, "Share only recordings that you have the right to share.");
  const dialog = h("dialog", { class: "share", onclose: () => dialog.remove() },
    h("h2", {}, `Share “${job.title}”`), text, linkRow, problem, rights, h("div", { class: "actions" }, close, stop, send, create));

  function draw() {
    const known = Boolean(link.value);
    text.textContent = known ? `${who} can play and download this song. Copy it now: it can't be shown again.`
      : job.shared ? "This song is shared. The link can't be shown again, but you can make a new one, which replaces it."
        : `${who} will be able to play and download this song, until you stop sharing or the song is deleted.`;
    linkRow.hidden = !known;
    if (send) send.hidden = !known;
    create.hidden = rights.hidden = known;
    create.textContent = job.shared ? "Make a new link" : "Create link";
    stop.hidden = !job.shared;
  }
  async function run(action) {
    problem.textContent = "";
    create.disabled = stop.disabled = true;
    try {
      await action();
      changed(job.shared);
    } catch (error) {
      problem.textContent = error.message;
    }
    create.disabled = stop.disabled = false;
    draw();
  }
  async function makeLink() {
    link.value = (await api("POST", `/api/jobs/${job.id}/share`)).link;
    job.shared = true;
    copyButton.textContent = "Copy";
  }
  async function stopSharing() {
    await api("DELETE", `/api/jobs/${job.id}/share`);
    job.shared = false;
    link.value = "";
    notify("Sharing stopped. The link no longer works.");
    dialog.close();
  }
  async function copy() {
    try {
      await navigator.clipboard.writeText(link.value);
      copyButton.textContent = "Copied";
    } catch {
      link.select(); // the browser refused; the user can copy it by hand
    }
  }
  draw();
  document.body.append(dialog);
  dialog.showModal();
}
