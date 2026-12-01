# Run the gateway from the downloaded binary (no Docker, no Go)

1. Unzip the file you downloaded and open a terminal in that folder.
2. Get a free Groq key at https://console.groq.com/keys (takes 1 minute).
3. Start it:

   **macOS / Linux**
   ```
   GROQ_API_KEY=gsk_your_key PROVIDERS_FILE=config/providers.cloud.json ./gateway
   ```
   **Windows (PowerShell)**
   ```
   $env:GROQ_API_KEY="gsk_your_key"; $env:PROVIDERS_FILE="config/providers.cloud.json"; .\gateway.exe
   ```
   On macOS, if it says the app can't be opened, run `xattr -d com.apple.quarantine gateway` once.

4. Open http://localhost:8080 and use the API key `sk-alpha-demo`.

Add `GEMINI_API_KEY` and/or `OPENROUTER_API_KEY` the same way to unlock more models. Any provider without a key is skipped automatically.
