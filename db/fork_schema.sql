-- Schema this fork adds on top of upstream. Idempotent, run on every startup after
-- the numbered migrations (see fork_schema.go). Do not add numbered migrations for
-- fork features: upstream keeps taking the next number and the two would collide.

-- claude-cli: LLM profile served by the local Claude Code CLI (subscription login).
-- kimi-oauth: LLM profile served by the Kimi Code API with the subscription's OAuth sign-in.
-- schema.sql already allows both, but on a new database migration 0014 narrows the
-- constraint again after schema.sql has run.
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_format_check;
ALTER TABLE llm_profiles ADD CONSTRAINT llm_profiles_format_check
    CHECK (format IN ('openai','anthropic','openai-responses','ollama','bedrock-gateway','claude-cli','kimi-oauth'));
