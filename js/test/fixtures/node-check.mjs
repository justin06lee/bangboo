// Run by build.test.ts with Node, on a fresh build. Apps mostly run the SDK on
// Node (Electron's main process), and the other tests run on Bun.
//
//   node node-check.mjs DIST FAKE_ENGINE

import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import * as http from "node:http";
import { inspect } from "node:util";

const [dist, engine] = process.argv.slice(2);
const sdk = await import(`${dist}/index.js`);
const client = await import(`${dist}/client.js`);
// Node has no customElements: importing the element does nothing, quietly.
await import(`${dist}/element.js`);
assert.equal(typeof globalThis.customElements, "undefined");
// One Gateway class, whichever entry it came from.
assert.equal(client.Gateway, sdk.Gateway);
assert.equal(client.GatewayError, sdk.GatewayError);

// A fake engine, started and stopped by closing its stdin.
const gw = await sdk.startGateway({ binary: engine });
assert.equal(gw.token, "t0ken");
assert.ok(!inspect(gw).includes("t0ken"));
assert.ok(gw.client instanceof client.Gateway);
await gw.stop();
assert.equal(await gw.exited, 0);

// The proxy, with Node's own WebSocket going through it to a stand-in gateway
// that takes the upgrade by hand and says what it saw.
const frame = (text) => {
  const p = Buffer.from(text);
  return Buffer.concat([Buffer.from([0x81, p.length]), p]);
};
const upstream = http.createServer((req, res) => res.end(JSON.stringify({ url: req.url, host: req.headers.host })));
upstream.on("upgrade", (req, socket) => {
  const accept = createHash("sha1").update(req.headers["sec-websocket-key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").digest("base64");
  socket.write(`HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ${accept}\r\n\r\n`);
  socket.write(frame(JSON.stringify({ url: req.url, host: req.headers.host, origin: req.headers.origin ?? null })));
  socket.on("data", (d) => {
    // One short masked text frame from the client: unmask it and send it back.
    const len = d[1] & 0x7f;
    const mask = d.subarray(2, 6);
    const text = Buffer.from(d.subarray(6, 6 + len).map((b, i) => b ^ mask[i % 4])).toString();
    socket.write(frame("echo:" + text));
  });
  socket.on("error", () => {});
});
await new Promise((r) => upstream.listen(0, "127.0.0.1", r));
const target = `http://127.0.0.1:${upstream.address().port}`;

const proxy = sdk.createProxy({ target, prefix: "/phaethon" });
const app = http.createServer((req, res) => {
  if (!proxy.handleRequest(req, res)) res.end("app");
});
app.on("upgrade", (req, socket, head) => {
  if (!proxy.handleUpgrade(req, socket, head)) socket.destroy();
});
await new Promise((r) => app.listen(0, "127.0.0.1", r));
const port = app.address().port;

const plain = await (await fetch(`http://127.0.0.1:${port}/phaethon/embed/phaethon-desk.js`)).json();
assert.deepEqual(plain, { url: "/embed/phaethon-desk.js", host: new URL(target).host });
assert.equal(await (await fetch(`http://127.0.0.1:${port}/elsewhere`)).text(), "app");
assert.equal((await fetch(`http://127.0.0.1:${port}/phaethon/v1/hosts`)).status, 404);

const got = await new Promise((resolve, reject) => {
  const ws = new WebSocket(`ws://127.0.0.1:${port}/phaethon/v1/desks/a/b/stream?t=bbe_1`);
  const msgs = [];
  ws.onmessage = (ev) => {
    msgs.push(String(ev.data));
    if (msgs.length === 1) ws.send("hi");
    else {
      ws.close();
      resolve(msgs);
    }
  };
  ws.onerror = () => reject(new Error("the socket failed"));
});
assert.deepEqual(JSON.parse(got[0]), { url: "/v1/desks/a/b/stream?t=bbe_1", host: new URL(target).host, origin: null });
assert.equal(got[1], "echo:hi");

app.closeAllConnections();
upstream.closeAllConnections();
app.close();
upstream.close();
console.log("node ok");
process.exit(0);
