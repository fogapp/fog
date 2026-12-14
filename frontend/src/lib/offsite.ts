// A bucket name nobody else has: Backblaze's names are shared by everyone
// on it.
export const suggestBucket = () =>
  "fog-" + Array.from(crypto.getRandomValues(new Uint8Array(5)), (b) => b.toString(16).padStart(2, "0")).join("");
