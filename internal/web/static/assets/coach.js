// The practice coach: a chat about the song on this page.
import { api, h } from "./dom.js";

const ideas = ["How should I start learning my part?", "Plan 20 minutes of practice", "I keep rushing. What can I do?"];

export function coachPanel(path, host, chords, practice) {
  const messages = [];
  const log = h("div", { class: "log", role: "log", "aria-live": "polite" });
  const input = h("textarea", { rows: 2, maxlength: "2000", placeholder: "Ask about practising this song", "aria-label": "Your question",
    onkeydown: (event) => {
      if (event.key === "Enter" && !event.shiftKey && !event.isComposing) {
        event.preventDefault();
        ask(input.value);
      }
    } });
  const send = h("button", { class: "main" }, "Ask");
  const starters = h("div", { class: "ideas" }, ...[...ideas, ...(chords ? ["What can I play over these chords?"] : [])].map((idea) => h("button", { type: "button", onclick: () => ask(idea) }, idea)));

  async function ask(text) {
    text = text.trim();
    if (!text || send.disabled) return;
    send.disabled = true;
    starters.remove();
    input.value = "";
    // Plain text elements: whatever the model writes, it cannot become markup.
    const question = h("p", { class: "mine" }, text);
    const answer = h("p", { class: "theirs waiting" }, "Thinking…");
    log.append(question, answer);
    answer.scrollIntoView({ block: "nearest" });
    messages.push({ role: "user", content: text });
    let reply = "";
    let problem = "";
    try {
      const response = await api("POST", path, { messages, practice: practice() }, { raw: true });
      const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
      let rest = "";
      let ended = false;
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        const lines = (rest + value).split("\n");
        rest = lines.pop();
        for (const line of lines.filter(Boolean)) {
          const part = JSON.parse(line);
          if (part.error) problem = part.error;
          if (part.end) ended = true;
          if (!part.text) continue;
          reply += part.text;
          answer.classList.remove("waiting");
          answer.textContent = reply;
        }
      }
      if (!ended && !problem) problem = "The answer was cut off.";
    } catch (error) {
      problem = error.message;
    }
    answer.classList.remove("waiting");
    if (reply.trim() && !problem) messages.push({ role: "assistant", content: reply });
    else messages.pop(); // so that the question can be asked again
    if (problem) {
      if (!reply) answer.remove();
      log.append(h("p", { class: "problem" }, problem));
      if (!reply) input.value = text;
    } else if (!reply.trim()) answer.textContent = "No answer came back. Try again.";
    send.disabled = false;
  }

  return h("section", { class: "coach" },
    h("h2", {}, "Practice coach"),
    log, starters,
    h("form", { onsubmit: (event) => (event.preventDefault(), ask(input.value)) }, input, send),
    h("small", {}, `Answers come from an AI at ${host} and can be wrong. It gets your questions, the song's title, length and tempo, and your player settings. It never gets the audio.`));
}
