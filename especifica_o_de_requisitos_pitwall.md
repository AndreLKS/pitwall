# PitWall — Especificação de Requisitos (Módulo de Telemetria Real-Time)

**Versão:** 1.0  
**Domínio:** Motorsport Engineering / High-Frequency Telemetry  
**Objetivo:** Construir uma plataforma de baixa latência para ingestão, processamento, armazenamento e visualização em tempo real de telemetria de corrida (60Hz–100Hz), aplicando conceitos reais de engenharia de pista (indexação por distância em metros, cálculo de *Live Delta Time* e separação *Hot/Cold Path*).

---

## 1. Visão Geral da Arquitetura

O sistema recebe pacotes binários de telemetria via UDP em alta frequência (oriundos de simuladores como *Assetto Corsa Competizione* / *Automobilista 2* ou de um *UDP Replayer* alimentado com dados reais via *FastF1*), processa os cálculos de pista em memória e entrega dados sincronizados em tempo real para o painel do *Pit Wall*.

```text
[Simulador / UDP Replayer (60Hz–100Hz)]
        │  Pacotes Binários UDP (Fire & Forget)
        ▼
[Ingestor UDP (Go)] ──► [NATS JetStream] ──► [QuestDB / ClickHouse (Cold Path - 100Hz Bruto)]
                                     │
                                     ▼
                       [Track Engine Processor (Go)]
                       • Detecção de abertura/fechamento de volta
                       • Indexação por Distância (metros)
                       • Cálculo de Live Delta Time vs. Volta de Referência
                       • Downsampling para UI (100Hz → 20Hz)
                                     │
                                     ▼
                     [WebSocket Hub] ──► [Pit Wall UI (React + Canvas/ECharts)]
```

---

## 2. Requisitos Funcionais (RF)

### Módulo 1: Fonte de Dados e *UDP Replayer*
* **RF-01 (Replayer de Telemetria Real):** Deve existir um utilitário (*UDP Replayer*) capaz de ler sessões reais exportadas via **FastF1** (em `.parquet` ou `.csv`) e disparar pacotes binários via UDP na cadência real da corrida (60Hz configurável) para múltiplos carros simultâneos.
* **RF-02 (Adaptador para Simuladores):** O contrato de ingestão deve ser extensível para receber pacotes UDP diretamente de simuladores de corrida (*Assetto Corsa Competizione* para Porsche Cup, *Automobilista 2* para Copa Truck/Stock Car).
* **RF-03 (Canais de Telemetria Mínimos):** Cada pacote deve conter: `CarID`, `SessionTimestamp`, `LapNumber`, `LapDistanceMeters`, `SpeedKmh`, `RPM`, `Gear`, `Throttle` (0–100%), `Brake` (0–100%), `SteeringAngle`, `TireTemp` (FL, FR, RL, RR) e coordenadas de pista (`PosX`, `PosY`).

### Módulo 2: Ingestão de Alta Frequência e Mensageria
* **RF-04 (Coletor UDP sem Bloqueio):** O serviço *UDP Ingestor* deve escutar em uma porta UDP dedicada, decodificar os pacotes binários e publicá-los no **NATS JetStream** sem bloquear o loop de leitura do socket (evitando *packet drops* no buffer do kernel).
* **RF-05 (Particionamento por Carro/Sessão):** As mensagens no NATS devem ser organizadas por assunto (*subject*) hierárquico, ex: `telemetry.<session_id>.<car_id>`.

### Módulo 3: *Track Engine* (Engenharia de Pista)
* **RF-06 (Detecção de Volta e Setores):** O processador deve detectar automaticamente o cruzamento da linha de chegada (quando `LapDistanceMeters` retorna próximo a `0` ou `LapNumber` incrementa), registrando o tempo total da volta concluída.
* **RF-07 (Armazenamento da Volta de Referência):** O sistema deve manter em memória a volta mais rápida da sessão (*Reference Lap*) por carro ou da sessão geral, discretizada em *buckets* de distância a cada **5 metros** (ex: `0m`, `5m`, `10m`, ..., `4305m`).
* **RF-08 (Cálculo de *Live Delta Time*):** A cada pacote recebido na distância $D$, o motor deve interpolar o tempo decorrido na volta atual $T_{atual}(D)$ contra o tempo da volta de referência $T_{ref}(D)$ e calcular:
  $$\Delta(D) = T_{atual}(D) - T_{ref}(D)$$
  Emitindo o resultado em milissegundos (negativo = mais rápido/verde; positivo = mais lento/vermelho).
* **RF-09 (Separação *Hot Path* vs. *Cold Path*):**
  * **Cold Path:** Um consumidor dedicado deve gravar 100% dos pacotes brutos (60Hz–100Hz) em lote (*batch insert*) no **QuestDB** ou **ClickHouse** para análise pós-sessão.
  * **Hot Path:** O processador deve realizar *downsampling* (reduzindo de 100Hz para ~20Hz) antes de enviar os frames ao *WebSocket Hub*, mantendo a interface fluida sem sobrecarregar o navegador.

### Módulo 4: Visualização (*Pit Wall UI*)
* **RF-10 (Mapa 2D da Pista ao Vivo):** Exibir o traçado do circuito (`PosX`, `PosY`) com marcadores em movimento representando a posição em tempo real de cada carro na pista.
* **RF-11 (Gráficos Sincronizados por Distância):** Exibir gráficos de **Velocidade (km/h)**, **Acelerador (%)** e **Freio (%)** com o **Eixo X em metros da pista** (não em tempo), sobrepondo a *Volta Atual* contra a *Volta de Referência*.
* **RF-12 (Painel de *Live Delta* e Pneus):** Exibir o indicador numérico e visual do *Live Delta Time*, marcha atual, RPM e mapa de calor da temperatura dos 4 pneus (`FL`, `FR`, `RL`, `RR`).

---

## 3. Requisitos Não-Funcionais (RNF)

### Performance e Baixa Latência
* **RNF-01 (Latência *Hot Path*):** A latência p99 entre o recebimento do pacote UDP no Ingestor e a entrega do frame processado no cliente WebSocket deve ser inferior a **50ms**.
* **RNF-02 (Throughput de Ingestão):** O pipeline deve sustentar no mínimo **2.000 pacotes/segundo** (20 carros × 100Hz) sem perda de pacotes (*UDP drop rate* < 0,1%) e sem crescimento contínuo de memória (*memory leak*).
* **RNF-03 (Eficiência de Memória):** O *UDP Ingestor* deve utilizar técnicas de baixo overhead (ex: `sync.Pool` em Go ou buffers pré-alocados em C++) para minimizar pausas de *Garbage Collection* no caminho crítico.

### Infraestrutura e Observabilidade
* **RNF-04 (Reprodutibilidade Local):** Toda a stack (NATS JetStream, QuestDB/ClickHouse, serviços de backend e frontend) deve subir com um único comando (`make up` / `docker compose up`).
* **RNF-05 (Métricas de Engenharia):** Expor métricas Prometheus para: taxa de pacotes UDP/s, pacotes descartados, latência de processamento do *Track Engine*, taxa de escrita no banco de séries temporais e conexões WebSocket ativas.

---

## 4. Contrato Binário do Pacote UDP (Referência)

Para minimizar overhead de serialização e largura de banda em 100Hz, o pacote UDP utiliza uma estrutura binária fixa (*Little-Endian*, 64 bytes):

```go
// TelemetryPacket (64 bytes - Fixed Binary Layout)
type TelemetryPacket struct {
    SessionTimestampMs uint64  // 8 bytes - Timestamp em ms
    CarID              uint16  // 2 bytes - Número/ID do carro
    LapNumber          uint16  // 2 bytes - Volta atual
    LapDistanceMeters  float32 // 4 bytes - Distância percorrida na volta (m)
    SpeedKmh           float32 // 4 bytes - Velocidade (km/h)
    RPM                uint16  // 2 bytes - Rotações por minuto
    Gear               int8    // 1 byte  - Marcha (-1 = R, 0 = N, 1..8)
    Throttle           uint8   // 1 byte  - Acelerador (0..100)
    Brake              uint8   // 1 byte  - Freio (0..100)
    SteeringAngle      float32 // 4 bytes - Ângulo do volante (rad)
    TireTempFL         float32 // 4 bytes - Temp. Pneu Dianteiro Esquerdo (°C)
    TireTempFR         float32 // 4 bytes - Temp. Pneu Dianteiro Direito (°C)
    TireTempRL         float32 // 4 bytes - Temp. Pneu Traseiro Esquerdo (°C)
    TireTempRR         float32 // 4 bytes - Temp. Pneu Traseiro Direito (°C)
    PosX               float32 // 4 bytes - Coordenada X na pista
    PosY               float32 // 4 bytes - Coordenada Y na pista
    Padding            [12]byte // 12 bytes - Alinhamento / Expansão futura
}
```

---

## 5. Estrutura de Repositório Sugerida

```text
pitwall/
├── cmd/
│   ├── udp-replayer/        # Dispara pacotes UDP a 60Hz–100Hz (dados FastF1)
│   ├── udp-ingestor/        # Coletor UDP de alta performance -> NATS
│   ├── track-engine/        # Cálculo de voltas, Live Delta e WebSocket Hub
│   └── cold-writer/         # Batch writer NATS -> QuestDB / ClickHouse
├── internal/
│   └── protocol/            # Struct binária UDP e encode/decode zero-alloc
├── scripts/
│   └── fetch_f1_session.py  # Script Python (FastF1) para baixar voltas reais
├── web/                     # Pit Wall UI (React + ECharts / Canvas)
├── deploy/
│   └── docker-compose.yml   # NATS JetStream, QuestDB, Prometheus, Grafana
├── Makefile                 # Automação (fetch-data, up, replay, test)
└── README.md                # Arquitetura, benchmarks e GIFs do dashboard
```

---

## 6. Critérios de Aceite (Definition of Done por Etapa)

* **Etapa 1 (Dados & Ingestão):** Script `fetch_f1_session.py` baixa uma sessão real (ex: Interlagos); `udp-replayer` dispara 20 carros a 60Hz; `udp-ingestor` recebe e publica no NATS com 0% de perda e métricas expostas.
* **Etapa 2 (Cold Path & Track Engine):** 100% dos pacotes gravados no QuestDB/ClickHouse via *batch insert*; *Track Engine* detecta virada de volta, salva a volta mais rápida em memória e calcula o *Live Delta Time* em tempo real com precisão de milissegundos.
* **Etapa 3 (Pit Wall UI):** Interface web conectada via WebSocket exibindo o mapa 2D da pista ao vivo, *Live Delta* atualizado a ~20Hz e gráficos de Velocidade/Freio/Acelerador sincronizados por **metros da pista** comparando a volta atual com a volta de referência.
* **Etapa 4 (Benchmark & Documentação):** Teste de carga comprovando latência p99 < 50ms a 2.000 pacotes/s e `README.md` documentado com diagrama de arquitetura e captura/GIF do dashboard em funcionamento.