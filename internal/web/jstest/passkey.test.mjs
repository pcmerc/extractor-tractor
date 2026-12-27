import assert from "node:assert/strict";
import test from "node:test";
import { createPasskey, fromBase64, hasPasskeys, passkeyProblem, toBase64, usePasskey } from "../static/assets/passkey.js";

const bytes = (...values) => Uint8Array.from(values);

test("bytes survive the way to the server and back", () => {
  for (const [data, text] of [[[], ""], [[0], "AA"], [[255, 239, 190], "_---"], [[1, 2, 3, 4], "AQIDBA"]]) {
    assert.equal(toBase64(bytes(...data)), text);
    assert.deepEqual([...fromBase64(text)], data);
  }
  assert.equal(toBase64(bytes(251, 255).buffer), "-_8");
});

test("the browser is asked for what the server wants, and answers it", async () => {
  assert.equal(hasPasskeys(), false);
  const asked = {};
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { credentials: {
    create: async ({ publicKey }) => {
      asked.create = publicKey;
      return { rawId: bytes(1).buffer, response: { clientDataJSON: bytes(2).buffer, getPublicKey: () => bytes(3).buffer, getAuthenticatorData: () => bytes(4).buffer, getPublicKeyAlgorithm: () => -7, getTransports: () => ["usb"] } };
    },
    get: async ({ publicKey }) => {
      asked.get = publicKey;
      return { rawId: bytes(1).buffer, response: { clientDataJSON: bytes(2).buffer, authenticatorData: bytes(3).buffer, signature: bytes(4).buffer, userHandle: bytes(5).buffer } };
    },
  } } });
  const question = { challenge: "AQID", site: "stems.example.com", user: "BAUG", algorithms: [-7, -257], passkeys: [{ id: "Bw", transports: ["internal"] }, { id: "CA" }] };
  assert.deepEqual(await createPasskey(question, "anna"), { transports: ["usb"], passkey: { id: "AQ", client_data: "Ag", data: "BA", key: "Aw", algorithm: -7 } });
  assert.deepEqual([...asked.create.challenge], [1, 2, 3]);
  assert.deepEqual(asked.create.rp, { id: "stems.example.com", name: "Extractor Tractor" });
  assert.deepEqual(asked.create.pubKeyCredParams, [{ type: "public-key", alg: -7 }, { type: "public-key", alg: -257 }]);
  assert.deepEqual(asked.create.excludeCredentials, [{ type: "public-key", id: bytes(7), transports: ["internal"] }, { type: "public-key", id: bytes(8) }]);
  assert.deepEqual(await usePasskey(question), { id: "AQ", client_data: "Ag", data: "Aw", signature: "BA" });
  assert.equal(asked.get.rpId, "stems.example.com");
  assert.equal(asked.get.allowCredentials.length, 2);
});

test("problems are told in words for musicians", async () => {
  const failing = (name) => Object.assign(new Error("The operation is insecure."), { name });
  assert.match(passkeyProblem(failing("NotAllowedError")), /Try again/);
  assert.match(passkeyProblem(failing("InvalidStateError")), /already/);
  assert.equal(passkeyProblem(new Error("What it says")), "What it says");
  navigator.credentials.get = async () => { throw failing("SecurityError"); };
  await assert.rejects(usePasskey({ challenge: "", site: "x", passkeys: [] }), /can't be used here/);
});
