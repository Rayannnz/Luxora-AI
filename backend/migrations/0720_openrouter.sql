-- OpenRouter becomes a provider of its own. Until now a firm used it as the provider "openai"
-- with OpenRouter's address typed in, which still works.
alter table firms drop constraint firms_ai_provider_check;
alter table firms add constraint firms_ai_provider_check
    check (ai_provider in ('local', 'bedrock', 'openai', 'openrouter'));
