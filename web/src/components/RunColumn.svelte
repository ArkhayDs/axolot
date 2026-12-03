<script lang="ts">
  import Icon from './Icon.svelte';
  import ModelName from './ModelName.svelte';
  import type { Run } from '../lib/api';
  import { DEFAULT_TEMPERATURE_HINT, UNMEASURED_HINT, checkDetail, checkLabel, duration, modelVersion, number, score } from '../lib/format';

  let { run, color, answers, average }: { run: Run; color: string; answers: number; average: number | null } = $props();
</script>

<article class="run">
  <ModelName name={run.label} {color} />
  <p class="cumul">{answers} {answers > 1 ? 'réponses' : 'réponse'}{#if average !== null}, moyenne {score(average)}/100{/if}. Dernière réponse :</p>
  {#if run.error}
    <p class="muted" title={UNMEASURED_HINT}>Non mesurée</p>
    <pre class="output">{run.error}</pre>
  {:else}
    {#if run.model_version}<p class="muted" title={run.model_version}>Version {modelVersion(run.model_version)}</p>{/if}
    <p class="figures">
      <strong class:zero={run.score === 0}>{score(run.score)}/100</strong>
      <span class="muted">{duration(run.total_ms)}, {number(run.tok_per_sec)} t/s</span>
    </p>
    {#if run.default_temperature}
      <p class="state state-warning" title={DEFAULT_TEMPERATURE_HINT}><span class="default-temp" aria-hidden="true">T°</span> Température par défaut du modèle</p>
    {/if}
    <ul>
      {#each run.checks ?? [] as check, index (index)}
        <li class="state" class:state-good={check.passed} class:state-critical={!check.passed}>
          <Icon name={check.passed ? 'check' : 'cross'} size={16} />
          <span class="check-text">{checkLabel(check)}{#if check.detail && !check.passed}<span class="muted"> : {checkDetail(check.detail)}</span>{/if}</span>
        </li>
      {/each}
    </ul>
    <details open>
      <summary>Sortie</summary>
      <pre class="output">{run.output}</pre>
    </details>
  {/if}
</article>

<style>
  .run {
    display: grid;
    align-content: start;
    gap: var(--s2);
    min-width: 0;
    padding: var(--s4);
    border: 1px solid var(--hairline);
    border-radius: var(--radius);
    background: var(--panel);
  }

  .cumul {
    color: var(--ink-2);
    font-size: var(--text-sm);
  }

  .figures {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--s1) var(--s3);
    font-variant-numeric: tabular-nums;
  }

  .figures strong {
    font-size: var(--text-lg);
  }

  .figures .zero {
    color: var(--critical);
  }

  .figures .muted {
    font-size: var(--text-sm);
  }

  ul {
    display: grid;
    gap: var(--s1);
    margin: 0;
    padding: 0;
    list-style: none;
  }

  li {
    align-items: flex-start;
  }

  .check-text {
    color: var(--ink);
  }

  summary {
    color: var(--ink-2);
    font-size: var(--text-sm);
    cursor: pointer;
  }

  details .output {
    margin-top: var(--s2);
  }
</style>
