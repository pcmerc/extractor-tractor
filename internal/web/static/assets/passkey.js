// Passkeys: a phone, a security key or the computer itself as the second step.

export const hasPasskeys = () => Boolean(globalThis.PublicKeyCredential && navigator.credentials);

// The server writes bytes as base64 for URLs, without padding.
export const fromBase64 = (text) => Uint8Array.from(atob(text.replaceAll("-", "+").replaceAll("_", "/")), (c) => c.charCodeAt(0));

export function toBase64(bytes) {
  let text = "";
  for (const byte of new Uint8Array(bytes)) text += String.fromCharCode(byte);
  return btoa(text).replaceAll("+", "-").replaceAll("/", "_").replace(/=+$/, "");
}

const references = (passkeys) => passkeys.map(({ id, transports }) => ({ type: "public-key", id: fromBase64(id), ...(transports ? { transports } : {}) }));

// What browsers say when something goes wrong is for programmers.
export function passkeyProblem(error) {
  switch (error.name) {
    case "NotAllowedError":
    case "AbortError":
      return "That was cancelled or took too long. Try again.";
    case "InvalidStateError":
      return "This device has a passkey for your account already.";
    case "SecurityError":
    case "NotSupportedError":
      return "This device can't be used here.";
    default:
      return error.message;
  }
}

async function ask(action) {
  try {
    return await action();
  } catch (error) {
    throw new Error(passkeyProblem(error));
  }
}

// Makes a passkey and returns what the server wants to know about it.
export async function createPasskey(question, user) {
  const made = await ask(() => navigator.credentials.create({ publicKey: {
    challenge: fromBase64(question.challenge),
    rp: { id: question.site, name: "Extractor Tractor" },
    user: { id: fromBase64(question.user), name: user, displayName: user },
    pubKeyCredParams: question.algorithms.map((alg) => ({ type: "public-key", alg })),
    excludeCredentials: references(question.passkeys),
    authenticatorSelection: { residentKey: "preferred", userVerification: "preferred" },
    attestation: "none",
  } }));
  const { response } = made;
  const key = response.getPublicKey?.();
  if (!key) throw new Error("This device can't be used here.");
  return {
    transports: response.getTransports?.() ?? [],
    passkey: { id: toBase64(made.rawId), client_data: toBase64(response.clientDataJSON), data: toBase64(response.getAuthenticatorData()), key: toBase64(key), algorithm: response.getPublicKeyAlgorithm() },
  };
}

// Has one of the passkeys answer the question.
export async function usePasskey(question) {
  const used = await ask(() => navigator.credentials.get({ publicKey: {
    challenge: fromBase64(question.challenge), rpId: question.site, allowCredentials: references(question.passkeys), userVerification: "preferred",
  } }));
  const { clientDataJSON, authenticatorData, signature } = used.response;
  return { id: toBase64(used.rawId), client_data: toBase64(clientDataJSON), data: toBase64(authenticatorData), signature: toBase64(signature) };
}
