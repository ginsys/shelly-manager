<template>
  <p class="agent-off" data-testid="agent-off">
    The Wi-Fi agent is switched off on this server. It runs without an admin key (security.admin_auth: none). To
    provision devices, set a port for the agent (server.agent_port), an agent key (security.agent_api_key) and
    security.agent_enrolment: strict, or use an admin key instead (security.admin_auth: key and
    security.admin_api_key).
  </p>
</template>
