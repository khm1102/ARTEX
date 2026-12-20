-- The idempotent schema supplies the DDL; this migration records the feature version.
-- kimi-oauth: LLM profile served by the Kimi Code API with the subscription's OAuth sign-in.
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_format_check;
ALTER TABLE llm_profiles ADD CONSTRAINT llm_profiles_format_check
    CHECK (format IN ('openai','anthropic','openai-responses','ollama','bedrock-gateway','claude-cli','kimi-oauth'));
