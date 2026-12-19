# with-ai Scenario Reference

`reference/with-ai` is a non-canonical scenario reference.

It shows the safe first path for AI service work using only the stable-tier
`x/ai` subpackages: `provider`, `session`, `streaming`, and `tool`.

The root `x/ai` family remains experimental. This scenario reference uses mock/offline
behavior and does not call live providers.

## What It Demonstrates

- mock-backed provider completion
- in-memory AI session state
- allow-listed tool execution
- explicit stream manager ownership
- normal Plumego route registration and `contract` responses

## Routes

- `POST /api/chat`
- `GET /api/ai/status`
- `POST /api/ai/order-summary` streams two plain-text chunks for a fixed demo
  order. One process represents one offline tenant with 20 admissions,
  including failed provider attempts. Restart resets that budget. A request
  deadline of five seconds bounds the provider context. No client-supplied
  tenant identity or real order data is used. The endpoint returns 429 when
  exhausted and 504 on provider timeout before streaming starts.

## Run

```bash
cd reference/with-ai
go run .
```
