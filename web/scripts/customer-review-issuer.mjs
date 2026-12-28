import { createHash, generateKeyPairSync, randomBytes, sign } from "node:crypto"
import { once } from "node:events"
import { createServer } from "node:http"

// Test-only OIDC provider for a single synthetic owner. Keep keys, codes and
// client credentials in memory for the lifetime of one local browser test.
export async function startIssuer(baseURL, actor) {
  const base = new URL(baseURL)
  if (base.origin !== baseURL || base.protocol !== "http:" || base.hostname !== "localhost" ||
      !base.port || !actor || typeof actor !== "string") {
    throw Error("expected a loopback browser fixture and synthetic user")
  }
  const callback = baseURL + "/api/auth/callback/oidc"
  const random = () => randomBytes(32).toString("base64url")
  const clientId = "tally-review"
  const clientSecret = random()
  const basic = "Basic " + Buffer.from(clientId + ":" + clientSecret).toString("base64")
  const { privateKey, publicKey } = generateKeyPairSync("rsa", { modulusLength: 2048 })
  const key = { ...publicKey.export({ format: "jwk" }), alg: "RS256", kid: random(), use: "sig" }
  const codes = new Map()
  const profile = { sub: actor, name: "Local owner", email: "pilot@tally.test", email_verified: true }
  const accessToken = random()
  const encode = data => Buffer.from(JSON.stringify(data)).toString("base64url")

  async function handle(req, res) {
    const json = (status, data) => {
      if (status >= 400) console.log("REVIEW_STAGE issuer", data.error)
      res.writeHead(status, { "Content-Type": "application/json", "Cache-Control": "no-store" })
      res.end(JSON.stringify(data))
    }
    if (req.headers.host !== new URL(issuer).host) return json(400, { error: "invalid_request" })
    const { pathname, searchParams: params } = new URL(req.url, issuer)
    if (req.method === "GET" && pathname === "/.well-known/openid-configuration") {
      return json(200, {
        issuer,
        authorization_endpoint: issuer + "/authorize",
        token_endpoint: issuer + "/token",
        userinfo_endpoint: issuer + "/userinfo",
        jwks_uri: issuer + "/jwks",
        subject_types_supported: ["public"],
        response_types_supported: ["code"],
        grant_types_supported: ["authorization_code"],
        token_endpoint_auth_methods_supported: ["client_secret_basic"],
        id_token_signing_alg_values_supported: ["RS256"],
        code_challenge_methods_supported: ["S256"],
        scopes_supported: ["openid", "profile", "email"],
      })
    }
    if (req.method === "GET" && pathname === "/userinfo") {
      if (req.headers.authorization !== "Bearer " + accessToken) return json(401, { error: "invalid_token" })
      return json(200, profile)
    }
    if (req.method === "GET" && pathname === "/jwks") return json(200, { keys: [key] })
    if (req.method === "GET" && pathname === "/authorize") {
      const challenge = params.get("code_challenge")
      if (params.get("client_id") !== clientId || params.get("redirect_uri") !== callback ||
          params.get("response_type") !== "code" || !params.get("scope")?.split(" ").includes("openid") ||
          params.get("code_challenge_method") !== "S256" || !/^[A-Za-z0-9_-]{43}$/.test(challenge ?? "")) {
        return json(400, { error: "invalid_request" })
      }
      const code = random()
      codes.set(code, { challenge, nonce: params.get("nonce"), expires: Date.now() + 60000 })
      const target = new URL(callback)
      target.searchParams.set("code", code)
      if (params.has("state")) target.searchParams.set("state", params.get("state"))
      res.writeHead(302, { Location: target.href, "Cache-Control": "no-store" })
      return res.end()
    }
    if (req.method === "POST" && pathname === "/token") {
      if (req.headers.authorization !== basic) return json(401, { error: "invalid_client" })
      let body = ""
      for await (const chunk of req) {
        body += chunk
        if (body.length > 4096) return json(400, { error: "invalid_request" })
      }
      const form = new URLSearchParams(body)
      const code = form.get("code")
      const grant = codes.get(code)
      codes.delete(code)
      const verifier = form.get("code_verifier") ?? ""
      if (!grant || grant.expires <= Date.now() || form.get("redirect_uri") !== callback ||
          form.get("grant_type") !== "authorization_code" || !/^[A-Za-z0-9._~-]{43,128}$/.test(verifier) ||
          createHash("sha256").update(verifier).digest("base64url") !== grant.challenge) {
        return json(400, { error: "invalid_grant" })
      }
      const now = Math.floor(Date.now() / 1000)
      const claims = {
        iss: issuer, aud: clientId, iat: now, exp: now + 300,
        ...profile,
      }
      if (grant.nonce !== null) claims.nonce = grant.nonce
      const input = encode({ alg: key.alg, kid: key.kid, typ: "JWT" }) + "." + encode(claims)
      const signature = sign("RSA-SHA256", Buffer.from(input), privateKey)
      return json(200, {
        access_token: accessToken, token_type: "Bearer", expires_in: 300,
        id_token: input + "." + signature.toString("base64url"),
      })
    }
    return json(404, { error: "not_found" })
  }

  const server = createServer((req, res) => {
    handle(req, res).catch(() => res.destroy())
  })
  server.listen(0, "127.0.0.1")
  await once(server, "listening")
  const issuer = "http://127.0.0.1:" + server.address().port
  return {
    issuer, clientId, clientSecret,
    close() {
      codes.clear()
      server.close()
      server.closeAllConnections()
    },
  }
}
