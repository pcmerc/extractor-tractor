// Telling whoever runs the site about a shared song.
import { api, h, notify } from "./dom.js";
import { field, formDialog } from "./forms.js";

// Also the words that admins read.
export const reasons = {
  copyright: "It uses my recording without my permission",
  private: "It shows something private",
  illegal: "It breaks the law in another way",
  other: "Something else",
};

export async function reportDialog(base) {
  const sent = await formDialog({
    title: "Report this song", submit: "Send report",
    content: [h("p", {}, "Whoever runs this site can then listen to the song and end the link. The person who shared it doesn't learn who reported it.")],
    fields: [
      h("label", { class: "field" }, h("span", {}, "What is wrong?"),
        h("select", { name: "reason", required: true }, h("option", { value: "" }, "Choose a reason"), ...Object.entries(reasons).map(([value, text]) => h("option", { value }, text)))),
      h("label", { class: "field" }, h("span", {}, "What should they know?"), h("textarea", { name: "text", rows: "4", maxlength: "1000" })),
      field("How can they reach you?", { name: "contact", type: "text", maxlength: "200", autocomplete: "off" }, "Only if you want an answer"),
    ],
    run: async (data) => (await api("POST", `${base}/report`, data)) ?? true,
  });
  if (sent) notify("Thank you. Your report was sent.");
}
