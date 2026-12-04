#!/bin/bash
set -e

# The image's binary is the one that runs: nothing is installed or updated
# here. A config that exists is the operator's and is left as it is. Without
# one, setup writes it from the environment (there is no terminal for the
# wizard), which needs PROVIDER_API_KEY and PROVIDER_MODEL.
CONFIG="$HOME/.config/flockadoo/config.yaml"
if [ ! -f "$CONFIG" ]; then
    if [ -z "${PROVIDER_API_KEY:-}" ]; then
        echo "Error: PROVIDER_API_KEY is required when there is no $CONFIG" >&2
        exit 1
    fi
    PROVIDER_TYPE="${PROVIDER_TYPE:-vllm}"
    if [ -z "${LLM_URL:-}" ]; then
        case "$PROVIDER_TYPE" in
            llama_cpp) LLM_URL="http://127.0.0.1:8081" ;;
            *)         LLM_URL="http://127.0.0.1:8000" ;;
        esac
    fi
    SETUP_ARGS=(setup --yes --no-start --config "$CONFIG"
                --api-key "$PROVIDER_API_KEY" --engine "$PROVIDER_TYPE"
                --llm-url "$LLM_URL" --port "${SERVER_PORT:-8080}")
    if [ -n "${PROVIDER_MODEL:-}" ]; then
        SETUP_ARGS+=(--model "$PROVIDER_MODEL")
    fi
    # Setup checks the model against the approved catalog and writes the config.
    if ! flockadoo "${SETUP_ARGS[@]}" </dev/null; then
        echo "Setup failed. Set PROVIDER_MODEL to an approved model that your engine serves." >&2
        echo "List the models this machine can serve: flockadoo compatibility --provider-type $PROVIDER_TYPE" >&2
        exit 1
    fi
fi

# Keep container running
exec "$@"
