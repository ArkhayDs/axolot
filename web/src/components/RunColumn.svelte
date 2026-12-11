<script lang="ts">
  import type { Run } from '../lib/api';
  import { DEFAULT_TEMPERATURE_HINT, UNMEASURED_HINT, checkDetail, checkLabel, duration, modelVersion, number, score } from '../lib/format';
  import { codeAsBlock, jsonAsCode } from '../lib/markdown';

  import Icon from './Icon.svelte';
  import Markdown from './Markdown.svelte';
  import ModelName from './ModelName.svelte';

  // codeLanguage: set for code cases only, so a bare code answer shows as a code block.
  let { run, color, answers, average, codeLanguage = '' }: { run: Run; color: string; answers: number; average: number | null; codeLanguage?: string } = $props();
  let raw = $state(false);

  const formatted = $derived(codeLanguage ? codeAsBlock(run.output, codeLanguage) : jsonAsCode(run.output));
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
      <div class="output formatted">
        <button class="raw-toggle" type="button" aria-pressed={raw} onclick={() => (raw = !raw)}>Brut</button>
        {#if raw}<pre>{run.output}</pre>{:else}<Markdown text={formatted} />{/if}
      </div>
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

  /* A grid item grows to its widest line by default: an unwrapped code line would push past the card. */
  details {
    min-width: 0;
  }

  details .output {
    margin-top: var(--s2);
  }

  .formatted {
    white-space: normal;
  }

  .formatted > pre {
    margin: 0;
    white-space: pre-wrap;
  }

  /* The box is already --ground: code blocks need another surface to stand out. */
  .formatted :global(.markdown pre) {
    background: var(--panel);
  }

  /* Sticky so it stays reachable while scrolling a long output. */
  .raw-toggle {
    position: sticky;
    top: 0;
    float: right;
    min-height: 28px;
    margin-left: var(--s2);
    padding: 0 var(--s2);
    border: 1px solid var(--axis);
    border-radius: var(--radius-sm);
    background: var(--raised);
    color: var(--ink);
    font-size: var(--text-sm);
    cursor: pointer;
  }

  .raw-toggle:hover {
    border-color: var(--accent);
  }

  .raw-toggle[aria-pressed='true'] {
    border-color: var(--accent);
    background: var(--accent);
    color: var(--on-accent);
  }
</style>
