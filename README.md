# School Monitor

**Avisos escolares importantes do WhatsApp, organizados em português e entregues no Telegram.**

O School Monitor é uma aplicação em Go para ajudar famílias a acompanhar a rotina escolar sem precisar reler todas as conversas do grupo. Ele acompanha um grupo de WhatsApp ou, quando habilitado no backoffice, todos os grupos da conta, envia textos e legendas ao Hermes para identificar informações relevantes e entrega alertas e um resumo diário pelo Telegram.

O foco atual são grupos escolares argentinos com mensagens em espanhol. As interpretações, orientações e notificações são produzidas em português.

A [especificação completa do projeto](SPEC.md) reúne as regras de negócio, os contratos, os critérios de aceitação e os limites do comportamento atual.

O [plano do backoffice](BACKOFFICE_PLAN.md) descreve a evolução prevista para consultas, configurações e controle operacional pela interface web.

O backoffice foi implementado nesta versão do código. Consulte o [guia de configuração e implantação](BACKOFFICE.md) para habilitar o painel autenticado, preparar as credenciais, fazer backup e atualizar a stack existente.

## Para que serve

Em um grupo escolar, um aviso sobre uma reunião pode ficar entre dezenas de respostas, agradecimentos e conversas informais. Mudanças de horário, listas de materiais e prazos de pagamento também podem aparecer em mensagens separadas.

O monitor procura transformar essas conversas em compromissos com título, data, situação, ação necessária e indicação da fonte. Ele usa mensagens anteriores e eventos já registrados como contexto para interpretar respostas, reconhecer repetições e atualizar um compromisso quando houver uma alteração.

Exemplos de informações que ele procura identificar:

- Reuniões de pais e mudanças de horário.
- Trabalhos, entregas e materiais solicitados.
- Passeios e atividades escolares.
- Pagamentos e prazos.
- Cancelamentos, urgências e comunicados.

A interpretação depende do modelo configurado no Hermes. O sistema orienta o modelo a não inventar datas nem tratar relatos de outros pais como confirmação oficial. Consulte a mensagem original antes de agir sobre uma interpretação.

## Como funciona

```mermaid
flowchart LR
    W[Grupo de WhatsApp] --> M[Textos e legendas]
    M --> S[(SQLite)]
    S --> A[Análise pelo Hermes]
    A --> E[Validação dos eventos]
    E --> F[(Fila persistente)]
    F --> T[Alertas no Telegram]
    S --> R[Resumo diário]
    R --> F
```

1. Uma conta é vinculada ao WhatsApp por QR Code, com a sessão salva localmente.
2. O monitor recebe mensagens do grupo definido em `GROUP_JID`, ignorando mensagens enviadas pela própria conta.
3. Os textos são persistidos no SQLite antes da análise.
4. Cada análise recebe até **30 mensagens pendentes**, até **40 mensagens anteriores já processadas** e os eventos conhecidos.
5. O Hermes retorna eventos estruturados. A aplicação valida chave, título, situação e formato da data.
6. A análise consolida os compromissos do lote e grava eventos e alertas na mesma transação.
7. O Telegram recebe os alertas e, após as 21h no fuso configurado, um resumo diário.

O ciclo roda a cada 30 segundos, sujeito ao tempo de processamento. As chamadas HTTP têm timeout de 180 segundos; esse intervalo não é uma garantia de entrega em tempo real.

## Alertas e resumo diário

Um evento com combinação de título e data ainda não registrada gera alerta quando:

- Tem data entre hoje e os próximos **14 dias**, inclusive.
- É marcado como urgente.
- Está cancelado.

O Hermes compara assunto, turma e contexto para reconhecer o mesmo compromisso com outro nome e reutilizar sua chave. Para a mesma data, o monitor também reconhece títulos com as mesmas palavras em outra ordem, inclusive com diferenças de caixa e pontuação. Mudanças de título, prazo, ação, situação ou urgência atualizam o compromisso e geram um único aviso de atualização por lote quando os alertas estão ativos. Uma repetição sem mudança nesses campos é ignorada.

A cada ciclo, eventos sem data expiram 48 horas após o primeiro registro. Eventos com prazo expiram na virada para o dia seguinte no fuso configurado.

Exemplo ilustrativo de notificação:

```text
🚨 School Monitor — Reunião de pais
Data: 2026-12-02
O que fazer: Confirmar presença na reunião das 18h.
```

O resumo diário inclui a quantidade de mensagens recebidas no dia, os compromissos dos próximos 14 dias e pendências urgentes ou canceladas sem data. Eventos com data fora da janela ficam fora do resumo, mesmo quando urgentes ou cancelados. A marca do resumo é persistida para impedir uma nova geração no mesmo dia após reinício.

A geração ocorre no primeiro ciclo bem-sucedido após as 21h. Não há recuperação automática de resumos de dias anteriores. Falhas na análise ou na entrega da fila podem adiar o resumo.

## Tecnologias e requisitos

- **Go 1.27.2 ou compatível**, conforme `go.mod`.
- **SQLite**, com o driver `github.com/mattn/go-sqlite3`; a compilação precisa de CGO e compilador C.
- **whatsmeow** para conexão com o WhatsApp.
- **Hermes** com API compatível com Chat Completions, modelo/provedor configurado e endpoint acessível.
- **Bot do Telegram** com token e identificador do chat de destino.
- **Docker e Docker Compose**, opcionais para execução em container.

O monitor chama exclusivamente o backend de análise definido em `HERMES_BASE_URL`. Ele não lê `OPENAI_API_KEY` nem possui fallback direto para OpenAI. O Hermes pode usar um provedor externo: o destino final do processamento depende da configuração dele.

## Configuração

Copie o exemplo e preencha os valores necessários:

```sh
cp .env.example .env
```

| Variável | Finalidade | Padrão / requisito |
| --- | --- | --- |
| `GROUP_NAME` | Nome exibido nas notificações; não seleciona o grupo | `3* Grado A` |
| `GROUP_JID` | Identificador exato do grupo monitorado | Obrigatório no modo individual; termina em `@g.us` |
| `TELEGRAM_TOKEN` | Token do bot de destino | Obrigatório em `monitor` ativo |
| `TELEGRAM_CHAT_ID` | Identificador do chat que receberá os avisos | Obrigatório em `monitor` ativo |
| `HERMES_BASE_URL` | URL da API de análise, terminada em `/v1` | Obrigatória para análise; exemplo: `http://localhost:8642/v1` |
| `HERMES_MODEL` | Modelo ou alias exposto pelo Hermes | `hermes-agent` |
| `HERMES_API_KEY` | Chave de autenticação da API do Hermes | Opcional para o cliente; depende do servidor |
| `HERMES_API_KEY_FILE` | Caminho de um arquivo com a chave do Hermes | Quando informado, tem prioridade sobre `HERMES_API_KEY` |
| `ALLOW_EXTERNAL_PROCESSING` | Habilita conexões e processamento no modo `monitor` | Somente `yes` ativa; qualquer outro valor mantém o processo pausado |
| `DATA_DIR` | Diretório da sessão e do banco do monitor | `./data`; `/data` no container |
| `TZ` | Fuso usado pelo monitor para datas e resumo | `America/Argentina/Buenos_Aires` |

O endereço `http://hermes:8642/v1` presente em `.env.example` pressupõe que esse nome seja acessível pela rede do container. Para execução local, ajuste o endereço para uma API alcançável pela sua máquina.

A aplicação Go **não carrega `.env` automaticamente**. O Docker Compose usa `env_file`; para execução direta, exporte as variáveis no terminal ou use seu gerenciador de ambiente. Ao fazer isso, mantenha valores com espaços devidamente entre aspas.

### Preparar o Hermes

A URL precisa apontar para a API, com caminho terminado em `/v1`. O cliente acrescenta `/chat/completions`. Rotas do painel como `/sessions` e `/models` não servem como endpoint de análise.

Use um backend de análise sem ferramentas habilitadas. Na configuração do Hermes usada por este projeto, isso corresponde a `platform_toolsets.api_server: []`. Confirme essa configuração na sua instalação antes de processar mensagens reais: o analisador só precisa produzir texto estruturado.

## Executar localmente

Compile e verifique o projeto:

```sh
go test ./...
go vet ./...
CGO_ENABLED=1 go build -o school-monitor .
```

Os exemplos abaixo pressupõem que as variáveis necessárias já estejam exportadas.

### 1. Verificar a análise com dados fictícios

```sh
./school-monitor check-hermes
```

Envia um comunicado escolar sintético ao Hermes e verifica se a resposta contém JSON válido e um compromisso na data esperada. O comando não conecta ao WhatsApp nem envia ao Telegram. A consulta ao backend ocorre independentemente de `ALLOW_EXTERNAL_PROCESSING`, pois esse comando foi solicitado explicitamente.

### 2. Vincular o WhatsApp e identificar o grupo

```sh
./school-monitor groups
```

Na primeira execução, escaneie o QR pelo menu **Dispositivos conectados → Conectar dispositivo** do WhatsApp. Após a autenticação, o comando lista os grupos com seus identificadores e nomes. Copie o identificador do grupo desejado para `GROUP_JID`.

O comando `groups` conecta ao WhatsApp independentemente da opção de processamento do monitor. Evite executá-lo simultaneamente com outro processo que use a mesma sessão.

### 3. Iniciar o monitoramento

Depois de configurar o grupo, Hermes e Telegram, e confirmar a autorização para processar as mensagens:

```sh
export ALLOW_EXTERNAL_PROCESSING=yes
./school-monitor monitor
```

Executar `./school-monitor` sem argumento também inicia o modo `monitor`.

Sem `ALLOW_EXTERNAL_PROCESSING=yes`, o processo permanece ativo e pausado, sem iniciar conexões com WhatsApp, Hermes ou Telegram. `Ctrl+C` ou `SIGTERM` encerram o processo.

## Executar com Docker Compose

Preencha `.env` e construa a imagem:

```sh
docker compose build
```

Com o monitor parado, use um container temporário para vincular a conta e descobrir o grupo. Ele utiliza o mesmo volume persistente:

```sh
docker compose run --rm monitor groups
```

Atualize `GROUP_JID` no `.env`. Verifique o Hermes com dados fictícios:

```sh
docker compose run --rm monitor check-hermes
```

Quando a configuração estiver pronta, defina `ALLOW_EXTERNAL_PROCESSING=yes` em `.env` e inicie:

```sh
docker compose up -d
docker compose logs -f monitor
```

O `compose.yaml` usa a imagem `school-monitor:local`, não publica portas e guarda os dados no volume `monitor-data`. Ele não cria o Hermes: configure um endpoint acessível ao container. `localhost` dentro do container aponta para o próprio container.

Para parar preservando os dados:

```sh
docker compose down
```

Evite `docker compose down -v` se precisar manter a sessão e o histórico: a opção `-v` remove o volume.

### Portainer

O Portainer desta instalação está em `http://192.168.1.81:9000/`, ambiente `local` (ID `3`), stack `school-monitor` (ID `2`).

O arquivo `portainer-stack.yaml` mantém a configuração anterior com a imagem `school-monitor:20261127-dedup` e pode ser usado para rollback. A stack de produção executa `school-monitor:20261127-backoffice-v2`; o backoffice está acessível na rede privada em `http://192.168.1.81:8088/backoffice/`. No momento, o painel reporta o WhatsApp desconectado; consulte `BACKOFFICE.md` para o estado da validação e diagnóstico.

A stack espera uma rede externa chamada `hermes_default`, compartilhada com o Hermes. A configuração de referência do backoffice está em `portainer-backoffice-stack.yaml`. Para atualizar a stack existente, mantenha seus valores de integração atuais, volume e redes; adicione o mapeamento de `192.168.1.81:8088` para `8080`, habilite o backoffice e configure os dois segredos diretamente no Portainer. O snapshot anterior à ativação está em `/data/backups/20261128T001737.603650279Z/` no volume da stack. Consulte `BACKOFFICE.md` para o estado atual da conexão WhatsApp.

Também é possível construir a imagem pelo Portainer, em **Images → Build a new image → Upload**, enviando um arquivo tar com o Dockerfile e o código na raiz. Na atualização da stack existente, preserve as variáveis, redes e volume e deixe **Re-pull image and redeploy** desativado para usar a imagem local.

A versão de 27/11/2026 inclui deduplicação por título e data e mensagens sem situação ou origem. A imagem anterior `school-monitor:hermes` foi preservada no host para rollback: basta restaurar essa referência na stack existente, sem remover o volume de dados.

`HERMES_API_KEY_FILE` precisa apontar para um arquivo efetivamente montado no container; os arquivos Compose fornecidos não criam esse mount automaticamente.

## Persistência e recuperação de falhas

O diretório de dados contém dois bancos:

| Arquivo | Conteúdo |
| --- | --- |
| `whatsapp.db` | Sessão vinculada do WhatsApp |
| `monitor.db` | Mensagens, eventos, fila de notificações e estado do resumo diário |

A aplicação mantém as seguintes garantias:

- A gravação dos eventos, dos alertas e da marcação do lote como processado ocorre em uma única transação.
- Se o Hermes falhar ou retornar uma análise inválida/incompleta, as mensagens continuam pendentes.
- Se a gravação da fila falhar, a transação desfaz também a gravação dos eventos.
- Notificações só são marcadas como enviadas depois da confirmação do Telegram.
- O resumo e a marca de geração diária são gravados juntos.

A entrega ao Telegram pode se repetir se houver falha após a aceitação da mensagem e antes de salvar a confirmação local. Mensagens longas são divididas em blocos; uma falha no meio do envio também pode repetir blocos já entregues. O projeto não oferece entrega exatamente uma vez.

Preserve o diretório ou volume de dados entre atualizações. Os bancos contêm conteúdo das conversas e credenciais de sessão; trate seus backups como dados privados.

## Arquitetura e organização do código

O projeto aplica separação de responsabilidades e inversão de dependências. As regras de negócio ficam independentes dos clientes de WhatsApp, Hermes, Telegram e SQLite.

```text
.
├── main.go                    # Ponto de entrada
├── internal/
│   ├── domain/                # Entidades, validação e regra de alertas
│   ├── application/           # Casos de uso e interfaces das dependências
│   ├── adapters/
│   │   ├── hermes/            # Solicitação e leitura da análise
│   │   ├── httpapi/           # Transporte HTTP compartilhado
│   │   ├── sqlite/            # Esquema, consultas e transações
│   │   ├── telegram/          # Envio e divisão das notificações
│   │   └── whatsapp/          # Sessão, conexão e recepção de mensagens
│   └── bootstrap/             # Configuração e composição da aplicação
├── main_test.go               # Regras de alerta, conexão e resumo persistente
├── hermes_test.go             # Contrato HTTP e respostas inválidas
├── architecture_test.go       # Reenvio, deduplicação e rollback
├── Dockerfile
├── compose.yaml
└── portainer-stack.yaml
```

A direção das dependências é **adaptadores → aplicação → domínio**. O pacote `bootstrap` conhece as implementações concretas e conecta as dependências.

Logs, erros, instruções do terminal e prompts são escritos em inglês. Os avisos enviados às famílias e os textos de eventos produzidos pelo analisador continuam em português.

A aplicação define três interfaces principais:

- `Repository`: operações de persistência, incluindo gravações atômicas.
- `Analyzer`: extração de eventos a partir de mensagens e contexto.
- `Notifier`: entrega do texto de uma notificação.

Para trocar o analisador ou o canal de entrega, implemente a interface correspondente e ajuste a composição em `bootstrap`. Para alterar uma regra escolar, procure o domínio ou o caso de uso responsável.

## Contrato de análise

O Hermes recebe `now`, `new_messages`, `previous` e `known_events`. A resposta deve conter uma lista `events`, inclusive quando vazia:

```json
{
  "events": [
    {
      "key": "reuniao-pais-dezembro",
      "title": "Reunião de pais",
      "date": "2026-12-02",
      "action": "Confirmar presença na reunião das 18h.",
      "status": "confirmed",
      "source": "Comunicado apresentado como oficial da escola.",
      "urgent": false
    }
  ]
}
```

A chave identifica o compromisso e deve permanecer estável em alterações ou cancelamentos. O prompt orienta o modelo a não incorporar a data na chave. `date` aceita `YYYY-MM-DD` ou string vazia; `status` aceita `confirmed`, `uncertain` ou `cancelled`.

JSON envolvido em cercas Markdown é aceito. Respostas sem `events`, com `events: null`, JSON inválido ou término por erro/truncamento são rejeitadas.

## Testes

```sh
go test ./...
go vet ./...
```

Os testes usam SQLite temporário, implementações de teste e servidores HTTP locais. Eles não exigem contas reais nem enviam mensagens a serviços externos.

A cobertura funcional inclui janela de 14 dias, urgências e cancelamentos, espera da reconexão autenticada do WhatsApp, resumo diário após reinício, configuração do Hermes, preservação de mensagens pendentes, reenvio da fila, deduplicação e rollback quando a fila falha.

## Limitações atuais

- Somente um grupo por instância.
- Somente textos e legendas; fotos, PDFs e áudios não são interpretados.
- Mensagens com mais de 12.000 caracteres Unicode são truncadas antes de serem persistidas.
- Não há busca automática do histórico anterior à vinculação.
- Não há limpeza automática do histórico nem política de retenção configurável.
- O backoffice web é opcional e precisa ser habilitado com autenticação; não há calendário ou criação automática de lembretes por horário.
- Eventos já conhecidos não geram um novo alerta apenas porque entraram na janela de 14 dias; podem aparecer no resumo diário.
- A precisão da extração depende do Hermes e do contexto disponível.

## Privacidade e operação

Ative o monitor apenas com autorização para processar as mensagens do grupo e enviá-las ao provedor configurado no Hermes e ao Telegram.

O projeto ignora `.env`, bancos, diretório de dados e arquivos locais da IDE no Git. Não publique tokens, QR Codes, sessões ou backups. O histórico operacional específico de uma instalação também fica fora do repositório.

As mensagens do grupo são tratadas no prompt como dados não confiáveis. Isso não substitui a configuração de um backend sem ferramentas e o controle de acesso aos serviços e aos arquivos de dados.
