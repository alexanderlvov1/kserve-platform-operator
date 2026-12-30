# kserve-platform-operator

## Syfte

Bygg en fristående, återanvändbar plattformskomponent som installerar
och förvaltar en KServe-baserad model-serving-miljö i Kubernetes.
Projektet ska vara användbart som en plattformsprodukt i ett större
enterprise-kluster, men kunna utvecklas och demonstreras lokalt utan ett
stort GPU-kluster.

Det här repot ska fokusera på **plattformens installation,
konfiguration, policyer och drift**. Det ska inte vara beroende av ett
separat MLOps-repo eller en viss modellpipeline.

## Målbild

En plattformsadministratör ska kunna:

1.  Installera eller uppgradera plattformen deklarativt.
2.  Välja KServe-installationsprofil och serving-arkitektur.
3.  Aktivera GPU-stöd utan att hårdkoda en viss GPU-modell.
4.  Skapa isolerade team-/projektmiljöer med rimliga
    standardinställningar.
5.  Få metrics, loggar och hälsostatus för serving-komponenterna.
6.  Validera installationen med en enkel exempelmodell och ett
    smoke-test.

**Primärt leveransmål:** en Helm-baserad plattform med tydliga values,
validering, dokumenterade profiler och automatiserade tester.

**Utökningsmål:** en Kubernetes Operator/CRD som deklarerar önskat
plattformstillstånd. Börja inte med en egen operator om Helm + GitOps
ger tillräcklig funktionalitet. En operator ska motiveras av faktisk
livscykelhantering, inte bara vara ett extra abstraktionslager.

## Avgränsning

Ingår:

-   KServe-installation och konfiguration.
-   Val av KServe deployment mode och beroenden enligt vald
    KServe-version.
-   ServingRuntime- och ClusterServingRuntime-exempel.
-   GPU scheduling-konfiguration och validering.
-   NVIDIA device plugin / GPU Operator integrationspunkter.
-   Namespace bootstrap, RBAC, ResourceQuota, LimitRange och
    NetworkPolicy-exempel.
-   Observability-integration: Prometheus metrics, Grafana dashboards
    och logg-/trace-rekommendationer.
-   Uppgraderings-, rollback- och felsökningsdokumentation.
-   Lokal utvecklingsprofil och enterprise-profil.

Ingår inte:

-   Fullständig modellträningspipeline.
-   Modellregister som måste användas av alla.
-   En viss organisations identitetsplattform.
-   Installation av NVIDIA-drivrutiner på varje möjlig
    Kubernetesdistribution.
-   Att låtsas att en CPU- eller Mac-test verifierar CUDA/GPU-funktion.

## Föreslagen repo-struktur

``` text
kserve-platform-operator/
├── README.md
├── LICENSE
├── docs/
│   ├── architecture.md
│   ├── compatibility.md
│   ├── gpu-prerequisites.md
│   ├── security.md
│   ├── operations.md
│   └── troubleshooting.md
├── charts/
│   └── kserve-platform/
│       ├── Chart.yaml
│       ├── values.yaml
│       ├── values-local.yaml
│       ├── values-enterprise.yaml
│       └── templates/
├── examples/
│   ├── namespaces/
│   ├── runtimes/
│   ├── gpu/
│   └── monitoring/
├── tests/
│   ├── helm/
│   ├── conformance/
│   └── smoke/
├── scripts/
│   ├── local-up.sh
│   ├── local-down.sh
│   └── verify-gpu.sh
└── .github/workflows/
```

Om en riktig operator senare införs, lägg till exempelvis `api/`,
`config/`, `controllers/` och `config/samples/` och dokumentera vilket
problem den löser som Helm inte löser.

## Arkitektur och designprinciper

### 1. Separera plattform från modell

Plattformen ska installera KServe och gemensamma beroenden. Modellernas
`InferenceService`-resurser ska ligga i separata namespaces eller
applikationsrepon. Plattformen ska inte behöva känna till modellens
namn, container eller artefakt-URI.

### 2. Versions- och distributionsmedvetenhet

-   Välj och dokumentera en testad Kubernetes-version och en testad
    KServe-version.
-   Pin:a Helm chart- och containerimage-versioner; använd inte
    `latest`.
-   Dokumentera vilka KServe-komponenter som installeras och vilka som
    är valfria.
-   Dokumentera skillnader mellan standard- och raw deployment mode om
    de används.
-   Håll cert-manager, ingress/gateway, Knative (om relevant för vald
    KServe-konfiguration), metrics och storage som explicita beroenden.
-   Skapa en kompatibilitetsmatris. Påstå inte stöd för en
    Kubernetesdistribution som inte har testats.

### 3. GPU-stöd ska vara en integrationspunkt

KServe skapar inte GPU-kapacitet i klustret. GPU-noder behöver redan
vara korrekt provisionerade med drivrutiner och Kubernetes device
plugin, eller hanteras av NVIDIA GPU Operator.

Dokumentera två alternativ:

-   **GPU Operator-managed:** klusteradministratören installerar och
    förvaltar NVIDIA GPU Operator och dess komponenter.
-   **Extern GPU management:** organisationen tillhandahåller
    drivrutiner/device plugin separat.

Plattformen ska kunna konfigurera exempelvis `nvidia.com/gpu` som
resurs, tolerations, node selectors, affinity och resource limits. Den
ska inte automatiskt installera drivrutiner på noder.

Leverantörsneutraliteten gäller enbart resursnamnet: `spec.gpu.resourceName`
kan vara t.ex. `nvidia.com/gpu`, `amd.com/gpu` eller `gpu.intel.com/i915`
(domän/namn; `kubernetes.io` och `requests.` avvisas) och används för
kapacitetskontrollen och ResourceQuota. Leverantörens device plugin och
serving runtime-images (CUDA respektive ROCm) väljs eller installeras inte
av operatorn. Se `docs/gpu.md` (engelska). Apple/Metal kan inte användas.

### 4. Flera profiler

Skapa minst följande profiler:

  -----------------------------------------------------------------------
  Profil                  Syfte                   Förväntad kapacitet
  ----------------------- ----------------------- -----------------------
  `local-cpu`             Mac/PC-utveckling och   CPU, liten modell
                          CI                      

  `local-gpu`             PC med NVIDIA GPU       En GPU, begränsat VRAM

  `enterprise-gpu`        Större kluster          Flera GPU-noder, quota
                                                  och policyer
  -----------------------------------------------------------------------

Profilerna ska vara konfigurationslager, inte separata implementationer.

## Arbetsplan

### Fas 0 -- Beslut och teknisk spike

-   Välj KServe-version och distributionsläge.
-   Bestäm om första releasen ska använda Helm enbart.
-   Verifiera installationskedjan på en lokal Kubernetesdistribution.
-   Dokumentera beroenden och eventuella krav på ingress/gateway och
    cert-manager.
-   Skriv en ADR som motiverar valen.

**Klart när:** en minimal KServe-installation kan installeras och
avinstalleras reproducerbart.

### Fas 1 -- Helm-plattform

-   Skapa chart med tydliga values och schema-validering.
-   Lägg till namespace-/tenant-bootstrap som valbara resurser.
-   Lägg till exempel på ServingRuntime och ClusterServingRuntime.
-   Lägg till resursgränser, RBAC och nätverkspolicyexempel.
-   Lägg till installation, uppgradering och rollback.

**Klart när:** en användare kan installera plattformen med en lokal
profil och en enterprise-profil utan att ändra templates.

### Fas 2 -- GPU och schemaläggning

-   Dokumentera krav på NVIDIA-drivrutiner, container toolkit och device
    plugin/GPU Operator.
-   Lägg till exempel för `nvidia.com/gpu`.
-   Lägg till node selectors, tolerations och affinity.
-   Lägg till ett verifieringsjobb som kontrollerar att Kubernetes
    annonserar GPU-resurser.
-   Lägg till ett separat workload-test som faktiskt kör CUDA och
    rapporterar GPU-användning.

**Klart när:** ett GPU-kluster kan schemalägga en testpod och en
modellpod på avsedda GPU-noder. Enbart `kubectl describe node` räcker
inte som bevis för att CUDA-inference fungerar.

### Fas 3 -- Observability och drift

-   Samla tillgängliga KServe-/runtime-metrics.
-   Skapa dashboard för request rate, error rate, latency och
    pod-/resursstatus.
-   Dokumentera GPU utilization och var den mäts (DCGM exporter eller
    motsvarande).
-   Lägg till larmexempel och runbooks.
-   Dokumentera loggar, tracing och korrelation med request IDs.

**Klart när:** en operatör kan identifiera felande modell, hög latency,
GPU-brist och kapacitetsproblem.

### Fas 4 -- Säkerhet och enterprise-härdning

-   Minsta privilegium för service accounts och RBAC.
-   Image pull secrets och privata registries.
-   Pod Security Standards eller motsvarande policy.
-   NetworkPolicy-exempel.
-   TLS och ingress/gateway.
-   ResourceQuota och LimitRange per team.
-   Secrets-hantering via extern secret manager där det är relevant.
-   SBOM, image scanning och signering som rekommenderade CI-steg.

**Klart när:** säkerhetsvalen är dokumenterade och exempel kan aktiveras
utan att lokala användare måste köra hela enterprise-stacken.

### Fas 5 -- Tester och release

-   Helm lint och template tests.
-   Schema-validering av values.
-   Install-/upgrade-/uninstall-test i lokal cluster.
-   Smoke-test som publicerar och anropar en liten modell.
-   GPU-test i separat GPU-runner eller manuellt dokumenterad miljö.
-   Release notes och kompatibilitetsmatris.

## Testmiljöer

### MacBook Pro M1 Pro, 32 GB RAM

Använd Colima eller Rancher Desktop med en lokal Kubernetesdistribution
som stöds av din miljö, exempelvis k3d eller kind.

-   Kör `local-cpu`.
-   Testa Helm, KServe-installation, CRD:er, RBAC, routing och en liten
    CPU-modell.
-   Använd en liten modell eller mock-runtime för snabba tester.
-   Begränsa antal komponenter och replicas.
-   Stäng av valfria observability-komponenter vid behov.

**Viktigt:** Apple Silicon har ingen NVIDIA CUDA-GPU. Denna miljö
verifierar Kubernetes- och plattformskonfiguration, inte NVIDIA GPU
scheduling eller CUDA inference.

### PC med NVIDIA GPU och 6 GB VRAM

-   Kör lokal Kubernetesdistribution med NVIDIA Container Toolkit och
    device plugin, om OS/distributionen stöder det.
-   Använd `local-gpu`.
-   Välj en liten modell med låg VRAM-förbrukning.
-   Sätt explicita GPU resource limits och minnesgränser.
-   Undvik att anta att alla modeller eller serving runtimes får plats
    på 6 GB.

**Viktigt:** kontrollera att GPU:n syns inne i podden och att
inference-processen faktiskt använder den. En pod som bara begär
`nvidia.com/gpu` är inte i sig bevis på GPU-acceleration.

`make test-e2e-gpu` kör ett leverantörsverktyg (t.ex. `nvidia-smi -L`) i en
pod mot aktuell kubectl-kontext och hoppar över testet (SKIP) om ingen nod
annonserar resursen; `make test-e2e-gpu-fake` låtsas bara annonsera en
resurs på kind och är **inte** hårdvaruverifiering. Det riktiga testet är
ännu inte körat på riktig GPU-hårdvara. Se `docs/operations.md`.

### Enterprise GPU-kluster

-   Använd separat GPU node pool.
-   Använd taints/tolerations och node affinity för GPU-workloads.
-   Sätt teamvisa quotas.
-   Testa flera GPU-modeller och olika VRAM-klasser.
-   Testa kapacitetsbrist, node drain, autoscaling och återhämtning.
-   Mät throughput, p95/p99 latency och GPU utilization under last.

## Definition of Done

Projektet är redo för en första publik release när:

-   [ ] En ny användare kan följa dokumentationen från tomt kluster till
    fungerande KServe-installation.
-   [ ] Lokala CPU-tester fungerar på Mac M1 Pro eller motsvarande.
-   [ ] GPU-profilen är testad på en riktig NVIDIA-miljö, eller tydligt
    markerad som ännu ej verifierad.
-   [ ] Minst en exempelmodell kan publiceras och anropas.
-   [ ] GPU scheduling och faktisk GPU inference har separata
    verifieringssteg.
-   [ ] Helm values är dokumenterade och validerade.
-   [ ] RBAC, quota, nätverk och TLS har dokumenterade exempel.
-   [ ] Metrics och en grundläggande dashboard finns.
-   [ ] Uppgradering, rollback och felsökning är dokumenterade.
-   [ ] Versionsmatris och kända begränsningar är publicerade.

## Vad projektet ska demonstrera

-   Kubernetes platform engineering.
-   Helm och deklarativ konfiguration.
-   KServe-installation och model-serving-arkitektur.
-   GPU scheduling och enterprise GPU-integration.
-   Multi-tenancy, säkerhet och resursstyrning.
-   Observability och operativ förvaltning.

## Viktiga principer för trovärdighet

Skilj alltid på:

1.  **Implemented** -- finns i repot.
2.  **Tested locally** -- testat på CPU eller lokal GPU.
3.  **Tested on GPU cluster** -- verifierat på ett riktigt GPU-kluster.
4.  **Production proven** -- använt i en faktisk produktionsmiljö.

Påstå inte enterprise- eller GPU-stöd som verifierat enbart för att
YAML-konfigurationen finns.
