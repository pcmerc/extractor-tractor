// Keeping a song beyond the time after which songs are deleted.
import { api, notify } from "./dom.js";

export function lifetime(job) {
  if (job.kept) return "kept";
  const days = Math.ceil((new Date(job.expires) - Date.now()) / 86400000);
  return days <= 1 ? "deleted within a day" : `deleted in ${days} days`;
}

export const canKeep = (job, limits) => job.state === "done" && (job.kept || limits.kept > 0);

export const keepLabel = (job) => (job.kept ? "Stop keeping" : "Keep");

// Keeps the song or stops that, and updates job.
export async function toggleKeep(job) {
  try {
    const { kept, expires } = await api(job.kept ? "DELETE" : "PUT", `/api/jobs/${job.id}/keep`);
    Object.assign(job, { kept, expires });
    notify(kept ? "This song stays until you delete it." : `This song will be ${lifetime(job)}.`);
  } catch (error) {
    notify(error.message, true);
  }
}
