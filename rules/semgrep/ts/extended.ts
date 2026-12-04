import { exec, execSync, spawn } from "child_process";
import crypto from "crypto";
import fs from "fs";
import http from "http";
import path from "path";

export function demo(db: any, req: any, res: any, userInput: string, el: any, payload: any, authToken: string) {
  // ruleid: minisca.ts.cwe78-child-process-exec
  exec(userInput);
  // ruleid: minisca.ts.cwe78-child-process-exec
  spawn("ls", [], { shell: true });
  // ok: minisca.ts.cwe78-child-process-exec
  execSync("echo ok");

  // ruleid: minisca.ts.cwe94-eval-new-function
  eval(userInput);

  // ruleid: minisca.ts.cwe89-sql-concat
  db.query(`SELECT * FROM events WHERE id = ${userInput}`);
  // ok: minisca.ts.cwe89-sql-concat
  db.query("SELECT * FROM events WHERE id = $1", [userInput]);

  // ruleid: minisca.ts.cwe22-fs-dynamic-path
  fs.readFileSync(userInput, "utf8");
  // ok: minisca.ts.cwe22-fs-dynamic-path
  fs.readFileSync("package.json", "utf8");

  // ruleid: minisca.ts.cwe22-path-join-dynamic
  path.join("/srv/data", userInput);
  // ok: minisca.ts.cwe22-path-join-dynamic
  path.join("src", "index.ts");

  // ruleid: minisca.ts.cwe79-dom-innerhtml
  el.innerHTML = userInput;
  // ok: minisca.ts.cwe79-dom-innerhtml
  el.innerHTML = "<span>safe</span>";

  // ruleid: minisca.ts.cwe79-res-send-dynamic
  res.send(userInput);
  // ok: minisca.ts.cwe79-res-send-dynamic
  res.send("ok");

  // ruleid: minisca.ts.cwe918-http-request-dynamic
  http.request(userInput);
  // ok: minisca.ts.cwe918-http-request-dynamic
  http.request("https://example.com");

  // ruleid: minisca.ts.cwe327-weak-crypto-hash
  crypto.createHash("md5");
  // ok: minisca.ts.cwe327-weak-crypto-hash
  crypto.createHash("sha256");

  // ruleid: minisca.ts.cwe330-math-random
  Math.random();

  // ruleid: minisca.ts.cwe295-tls-reject-unauthorized
  const tlsOpts = { rejectUnauthorized: false };

  // ruleid: minisca.ts.cwe1321-object-assign-dynamic
  Object.assign({}, payload);
  // ok: minisca.ts.cwe1321-object-assign-dynamic
  Object.assign({}, { ok: true });

  // ruleid: minisca.ts.cwe601-res-redirect-dynamic
  res.redirect(userInput);
  // ok: minisca.ts.cwe601-res-redirect-dynamic
  res.redirect("/dashboard");

  // ruleid: minisca.ts.cwe532-console-log-dynamic
  console.log("hdr", authToken);
  // ok: minisca.ts.cwe532-console-log-dynamic
  console.log("status", 200);

  // ruleid: minisca.ts.cwe1333-dynamic-regexp
  new RegExp(userInput);
  // ok: minisca.ts.cwe1333-dynamic-regexp
  new RegExp("^[a-z]+$");

  return { tlsOpts, req };
}
