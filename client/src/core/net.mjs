// HTTPS and DNS for the app. Certificates are always verified, against the
// authorities that come with the app and the ones Windows trusts, which is
// where a company adds its own. The lab can add one more and choose a DNS
// server. Nothing here turns verification off, and nor does the environment:
// Node by itself also takes NODE_EXTRA_CA_CERTS and
// NODE_TLS_REJECT_UNAUTHORIZED (S64).
import dns from 'node:dns';
import https from 'node:https';
import tls from 'node:tls';

export class HttpError extends Error {
  constructor(status, message, body = {}) {
    super(message);
    this.status = status;
    // body is the answer's JSON object, when it was one.
    this.body = body;
  }
}

// Unreachable is a request that got no answer: the network, the name, the
// connection or its certificate failed, or the server took too long. It
// carries the reason in its message, and Node's code for it, such as
// CERT_HAS_EXPIRED, when there is one.
export class Unreachable extends Error {
  constructor(message, code) {
    super(message);
    this.code = typeof code === 'string' ? code : '';
  }
}

export class Net {
  constructor({ resolver, extraCA } = {}) {
    const ca = [...tls.rootCertificates];
    try { ca.push(...tls.getCACertificates('system')); } catch { /* the app's own are enough to start */ }
    if (extraCA) ca.push(extraCA);
    this.agent = new https.Agent({ ca, rejectUnauthorized: true, keepAlive: true, maxSockets: 8, minVersion: 'TLSv1.2' });
    this.resolver = new dns.promises.Resolver({ timeout: 5000, tries: 2 });
    if (resolver) {
      this.resolver.setServers([resolver]);
      this.lookup = (host, opts, cb) => {
        this.resolver.resolve4(host).then(
          (addrs) => (opts && opts.all ? cb(null, addrs.map((a) => ({ address: a, family: 4 }))) : cb(null, addrs[0], 4)),
          (err) => cb(err),
        );
      };
    }
  }

  async txt(name) {
    const records = await this.resolver.resolveTxt(name);
    return records.map((chunks) => chunks.join(''));
  }

  // request sends one HTTPS request. body may be an object (sent as JSON) or
  // a Buffer. The answer is parsed as JSON unless raw is set. app is the app's
  // version, given only to the person's own server when joining and signing in.
  // sig is a signature with this computer's sign-in key over what it asks.
  // dated hears the time the server gave with its answer, whatever that is.
  // signal ends the request when it is aborted, as when the app stops while
  // it waits for mail.
  request(method, url, { body, token, app, sig, dated, signal, raw = false, timeout = 30000, limit = 64 << 20 } = {}) {
    return new Promise((resolve, reject) => {
      const u = new URL(url);
      if (u.protocol !== 'https:') return reject(new Error('HTTPS only'));
      const headers = {};
      let data;
      if (Buffer.isBuffer(body)) {
        data = body;
        headers['Content-Type'] = 'application/octet-stream';
      } else if (body !== undefined) {
        data = Buffer.from(JSON.stringify(body));
        headers['Content-Type'] = 'application/json';
      }
      if (data) headers['Content-Length'] = data.length;
      if (token) headers.Authorization = 'Bearer ' + token;
      if (app) headers['Mohur-App'] = app;
      if (sig) headers['Mohur-Signature'] = sig;
      const req = https.request(u, { method, headers, agent: this.agent, lookup: this.lookup, timeout, signal }, (res) => {
        const date = Date.parse(res.headers.date);
        if (dated && Number.isFinite(date)) dated(date);
        const chunks = [];
        let size = 0;
        res.on('data', (c) => {
          size += c.length;
          if (size > limit) req.destroy(new Error('response too large'));
          else chunks.push(c);
        });
        res.on('end', () => {
          const buf = Buffer.concat(chunks);
          if (res.statusCode !== 200) {
            let msg = `server answered ${res.statusCode}`;
            let body = {};
            try {
              const parsed = JSON.parse(buf.toString('utf8'));
              if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) body = parsed;
            } catch { /* keep */ }
            if (typeof body.error === 'string' && body.error) msg = body.error;
            return reject(new HttpError(res.statusCode, msg, body));
          }
          if (raw) return resolve(buf);
          try { resolve(JSON.parse(buf.toString('utf8'))); } catch (e) { reject(e); }
        });
        res.on('error', (e) => reject(new Unreachable(e.message, e.code)));
      });
      req.on('timeout', () => req.destroy(new Error('request timed out')));
      req.on('error', (e) => reject(new Unreachable(e.message, e.code)));
      if (data) req.write(data);
      req.end();
    });
  }
}
