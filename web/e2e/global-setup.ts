export default async function setup() {
  if (process.env.E2E_UI_CONTRACT === "1") return;
  const base = process.env.E2E_BASE_URL || "http://localhost:8080";
  try {
    const response = await fetch(`${base}/healthz`, {
      signal: AbortSignal.timeout(5000),
    });
    if (!response.ok) throw new Error(`healthz status ${response.status}`);
  } catch (error) {
    throw new Error(
      `Real backend is required at ${base}: ${error instanceof Error ? error.message : String(error)}. Build/start backend 001 and its real embedweb assets first. For frontend-only contract mocks use npm run test:ui.`,
    );
  }
}
