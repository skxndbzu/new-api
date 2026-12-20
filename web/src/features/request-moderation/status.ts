import type { TFunction } from 'i18next'

export function statusLabel(value: string, t: TFunction): string {
  const labels: Record<string, string> = {
    upstream_blocked: t('Upstream safety blocks'),
    moderation_storage_capacity: t(
      'Storage is full. Only the upstream block metadata was retained; manual review is required.'
    ),
    'review channel is disabled': t(
      'Review channel disabled; waiting for recovery'
    ),
    warning_email: t('Send warning email'),
    disable_account: t('Disable user account'),
    succeeded: t('Completed'),
    skipped: t('Skipped'),
    action_action_unknown: t('Result unknown'),
    unknown: t('Unknown role'),
    action_result_unknown: t(
      'Execution was interrupted. Check the email server or account status before taking further action.'
    ),
    action_no_longer_applicable: t(
      'Cancelled because the policy or verdict changed.'
    ),
    mail_delivery_failed: t(
      'Email delivery failed. Check SMTP settings and the bound email.'
    ),
    account_disable_failed: t(
      'Account suspension did not finish. Check the user status and server logs.'
    ),
    action_execution_failed: t('Action failed. Check the server logs.'),
    user_email_missing: t('The user has no valid bound email.'),
    protected_account: t(
      'Administrator accounts cannot be automatically suspended.'
    ),
    account_already_disabled: t('The account is already disabled.'),
    user_not_found: t('User does not exist'),
    invalid_result_json: t(
      'The review model did not return valid JSON. Check whether the upstream blocked the content or use another review model.'
    ),
    invalid_result_schema: t(
      'The review result does not match the required format. No automatic restriction was applied.'
    ),
    review_output_truncated: t(
      'The review output was truncated. Try a shorter request or another review model.'
    ),
    review_model_refusal: t(
      'The review model refused this content. No automatic restriction was applied.'
    ),
    review_transport_failed: t(
      'Could not connect to the review model. Check the channel and try again.'
    ),
    pending: t('Pending'),
    running: t('Running'),
    retry: t('Retry'),
    paused: t('Paused'),
    budget_paused: t('Budget paused'),
    failed: t('Failed'),
    expired: t('Expired'),
    completed: t('Completed'),
    safe: t('Safe'),
    suspicious: t('Suspicious'),
    violation: t('Violation'),
    uncertain: t('Uncertain'),
    selected: t('Channel selected'),
    relay_failed: t('Relay failed'),
    relay_completed: t('Relay completed'),
    monitored: t('Monitored attempts'),
    keyword: t('Keyword matches'),
    sample: t('Sampled requests'),
    attachment: t('Attachment review'),
    user_coverage: t('Per-user review coverage'),
    enqueued: t('Queued for review'),
    skipped_not_sampled: t('Not sampled'),
    coverage_incomplete: t('Incomplete coverage'),
    dropped_body_size: t('Dropped: body too large'),
    dropped_memory_pressure: t('Dropped: memory pressure'),
    memory_paused: t('Memory protection pauses'),
    memory_resumed: t('Resumed after memory pressure'),
    dropped_queue_full: t('Dropped: queue full'),
    dropped_database: t('Dropped: database unavailable'),
    dropped_snapshot: t('Dropped: snapshot failed'),
    dropped_ingress_busy: t('Dropped: ingress busy'),
    dropped_attempt: t('Lost channel attempt updates'),
    dropped_storage_capacity: t('Dropped: storage capacity'),
    model_completed: t('Completed model calls'),
    model_failed: t('Failed model calls'),
    parse_failed: t('Parsing failed'),
    worker_database_error: t('Worker database errors'),
    completion_error: t('Result persistence errors'),
    refresh_error: t('Cache refresh errors'),
    cleanup_error: t('Retention cleanup errors'),
    machine: t('Machine review'),
    human: t('Human review'),
    failure: t('Failed'),
    requeue: t('Review again'),
    stale_attempt: t('Expired worker result'),
    jailbreak: t('Safety bypass'),
    malicious_cyber: t('Malicious cyber activity'),
    unauthorized_access: t('Unauthorized access'),
    other: t('Other'),
    unresolved_history: t('Referenced history unavailable'),
    tool_calls_not_scanned: t('Tool calls not scanned'),
    non_message_input: t('Non-message input'),
    unsupported_input: t('Unsupported input'),
    unsupported_content: t('Unsupported content'),
    tokenized_prompt: t('Tokenized prompt'),
    unsupported_prompt: t('Unsupported input'),
    unsupported_protocol: t('Unsupported protocol'),
    tool_schema_not_scanned: t('Tool schemas not scanned'),
    no_text: t('No text'),
    message_limit: t('Message limit reached'),
    unknown_role: t('Unknown role'),
    scan_truncated: t('Scan truncated'),
    review_truncated: t('Review truncated'),
    attachments_or_blocks_not_scanned: t(
      'Attachments or content blocks not scanned'
    ),
    attachment_unavailable: t('Attachment unavailable or invalid'),
    attachment_limit: t('Attachment size or count limit reached'),
    remote_attachment_not_retained: t(
      'Remote attachment content is not retained. Human review is required.'
    ),
    document_coverage_incomplete: t(
      'Document images or spreadsheet rows may not be fully covered'
    ),
    review_file_requires_responses: t(
      'Use a Responses review channel for this file'
    ),
    review_context_limit: t(
      'Review text exceeds the one-million-token input limit'
    ),
    review_responses_channel_unsupported: t(
      'Responses review requires an OpenAI-compatible channel'
    ),
    user: t('User'),
    system: t('System'),
    developer: t('Developer'),
    assistant: t('Assistant'),
    model: t('Assistant'),
    tool: t('Tool'),
    function: t('Tool'),
    tool_description: t('Tool description'),
  }
  return labels[value] ?? value
}
