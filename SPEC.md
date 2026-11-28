# Especificação do School Monitor

O School Monitor acompanha um grupo escolar de pais e mães no WhatsApp, identifica compromissos em mensagens em espanhol e entrega orientações em português pelo Telegram. Esta especificação consolida o código atual do projeto, incluindo o backoffice opcional e as decisões acordadas em 27 de novembro de 2026. A versão efetivamente implantada é identificada nas notas de operação; implementação local e implantação são estados distintos.

## Problema

Pais e mães precisam localizar datas, materiais, pagamentos, reuniões e outras obrigações entre muitas conversas informais. Avisos podem aparecer em mensagens separadas, ser encaminhados novamente ou receber complementos, tornando difícil saber o que exige ação.

Repetições interpretadas como novos eventos geram registros e alertas redundantes. Além disso, a exibição de situação técnica e origem torna as notificações mais longas sem atender à preferência da família para um grupo composto por responsáveis de alunos.

O produto deve reduzir a necessidade de reler conversas, preservar os compromissos identificados e apresentar título, data e ação necessária. A interpretação de relatos de responsáveis deve continuar sem presumir confirmação oficial da escola.

## Solução

Uma aplicação persistente recebe mensagens de um único grupo autorizado, grava os textos localmente e solicita ao Hermes uma análise com contexto recente e eventos conhecidos. Ela valida a resposta, ignora eventos com título e data já conhecidos e salva os demais junto com seus alertas em uma transação.

O Telegram recebe alertas de eventos dentro da janela de 14 dias, urgentes ou cancelados. Após as 21h, recebe também um resumo diário dos compromissos elegíveis e da quantidade de mensagens recebidas no dia. Alertas e itens do resumo exibem título, data e ação, sem situação ou origem.

O processamento depende de ativação explícita. Mensagens, eventos, notificações e controle diário persistem entre reinícios. Falhas de análise mantêm mensagens pendentes; falhas de entrega mantêm notificações na fila.

### Vocabulário

| Termo | Significado |
| --- | --- |
| Mensagem | Texto ou legenda recebida do grupo, identificado pelo ID do WhatsApp. |
| Mensagem pendente | Mensagem persistida que ainda não participou de uma análise confirmada no banco. |
| Contexto anterior | Até 40 mensagens já processadas, usadas para interpretar novas mensagens. |
| Evento | Compromisso ou comunicado escolar estruturado pelo analisador. |
| Evento conhecido | Estado de um evento atualmente persistido no banco. |
| Identidade de repetição | Combinação exata de título e data de um evento. |
| Chave do evento | Identificador técnico usado para persistir e atualizar o estado de um compromisso. |
| Alerta | Notificação individual criada para um evento elegível e não repetido. |
| Fila persistente | Notificações gravadas que aguardam confirmação de entrega. |
| Ciclo | Entrega da fila, análise das mensagens, geração do resumo e nova entrega da fila. |
| Resumo diário | Consolidação gerada uma vez por dia local, a partir das 21h. |

## Histórias de usuário

1. Como responsável por um aluno, quero acompanhar um grupo escolar específico, para receber avisos relevantes para minha família.
2. Como responsável por um aluno, quero receber interpretações em português de mensagens em espanhol, para compreender rapidamente as orientações.
3. Como responsável por um aluno, quero identificar reuniões e mudanças de horário, para organizar minha agenda.
4. Como responsável por um aluno, quero identificar trabalhos, entregas e materiais, para preparar o que o aluno precisa.
5. Como responsável por um aluno, quero identificar passeios e atividades escolares, para acompanhar autorizações e preparativos.
6. Como responsável por um aluno, quero identificar pagamentos e prazos, para cumprir minhas obrigações.
7. Como responsável por um aluno, quero que conversas informais e agradecimentos sejam ignorados na extração, para reduzir avisos sem ação útil.
8. Como responsável por um aluno, quero que respostas sejam interpretadas com contexto anterior, para entender referências a comunicados recentes.
9. Como responsável por um aluno, quero que o analisador considere compromissos já conhecidos, para reconhecer repetições e alterações.
10. Como responsável por um aluno, quero que o sistema preserve a ausência de uma data informada, para evitar compromissos inventados.
11. Como responsável por um aluno, quero que relatos de outros responsáveis sejam tratados com cautela, para evitar presumir confirmação da escola.
12. Como responsável por um aluno, quero receber alertas dos compromissos entre hoje e os próximos 14 dias, para agir com antecedência.
13. Como responsável por um aluno, quero receber urgências e cancelamentos elegíveis mesmo sem data, para perceber avisos imediatos.
14. Como responsável por um aluno, quero que eventos com o mesmo título e a mesma data sejam ignorados, para evitar novos registros e alertas da mesma informação.
15. Como responsável por um aluno, quero que essa validação funcione com chaves ou descrições diferentes, para evitar repetições produzidas pelo analisador.
16. Como responsável por um aluno, quero que repetições sejam identificadas dentro de um mesmo lote, para receber apenas o primeiro evento daquela combinação de título e data.
17. Como responsável por um aluno, quero que a validação continue após reinícios, para evitar reenvios por perda de memória do processo.
18. Como responsável por um aluno, quero distinguir eventos em dias, meses ou anos diferentes, para acompanhar ocorrências distintas do mesmo compromisso.
19. Como responsável por um aluno, quero receber título, data e o que fazer, para entender cada alerta rapidamente.
20. Como responsável por um aluno, quero que situação e origem não apareçam nas mensagens, para manter os avisos concisos.
21. Como responsável por um aluno, quero receber um resumo após as 21h, para revisar os compromissos e pendências do dia.
22. Como responsável por um aluno, quero saber quantas mensagens o monitor recebeu naquele dia, para dimensionar a atividade do grupo.
23. Como responsável por um aluno, quero receber um resumo mesmo sem compromissos elegíveis, para saber que não foram identificadas pendências na janela.
24. Como responsável por um aluno, quero evitar uma segunda geração do resumo ao reiniciar o monitor no mesmo dia, para reduzir avisos redundantes.
25. Como operador, quero vincular a conta por QR Code e reutilizar a sessão, para manter o monitor em execução sem pareamentos frequentes.
26. Como operador, quero listar os grupos disponíveis, para configurar o identificador correto do grupo escolar.
27. Como operador, quero aguardar uma conexão autenticada antes de consultar grupos, para suportar a reconexão posterior ao pareamento.
28. Como operador, quero que mensagens de outros grupos e da própria conta sejam ignoradas, para limitar o processamento ao escopo configurado.
29. Como operador, quero persistir mensagens antes de analisar, para que falhas posteriores permitam novas tentativas.
30. Como operador, quero manter mensagens pendentes quando a análise falhar ou for inválida, para evitar perda silenciosa de comunicados.
31. Como operador, quero gravar eventos, alertas e processamento do lote atomicamente, para impedir estados parciais.
32. Como operador, quero reenviar notificações cuja entrega não foi confirmada, para recuperar falhas temporárias do Telegram.
33. Como operador, quero configurar o Hermes e suas credenciais, para usar o backend de análise escolhido.
34. Como operador, quero testar o Hermes com conteúdo fictício, para verificar a integração antes de processar mensagens reais.
35. Como operador, quero que o monitor permaneça pausado até a ativação explícita, para controlar o início das conexões e do processamento externo.
36. Como operador, quero preservar sessão e histórico em armazenamento persistente, para atualizar ou reiniciar a aplicação sem perder seu estado.
37. Como operador, quero executar o monitor localmente ou em container, para adequá-lo à infraestrutura disponível.
38. Como mantenedor, quero testar comportamentos com banco temporário e dependências simuladas, para verificar o produto sem contas ou mensagens reais.

## Decisões de implementação

### Arquitetura e responsabilidades

O domínio contém as entidades, a validação dos eventos e a regra de elegibilidade de alertas. A aplicação coordena análise, deduplicação, persistência, resumo e entrega. Adaptadores implementam WhatsApp, Hermes, Telegram, HTTP e SQLite. A inicialização carrega a configuração, conecta as dependências e executa o ciclo.

As três interfaces centrais são Repository, Analyzer e Notifier. O repositório oferece mensagens pendentes, contexto anterior, eventos conhecidos, transações de análise, fila de entrega e controle do resumo. O analisador recebe contexto e retorna eventos. O notificador entrega o corpo de uma notificação. As regras de negócio não dependem diretamente dos clientes externos.

Logs, mensagens de erro, instruções do terminal, marcações técnicas de conteúdo e prompts do analisador são escritos em inglês. Mensagens originais preservam seu idioma, e os alertas, resumos e textos de eventos destinados às famílias continuam em português. A tradução dos textos técnicos vale para novas execuções; registros históricos já persistidos não são reescritos.

A execução pressupõe uma instância ativa por sessão e banco. O ciclo é sequencial; não há coordenação de deduplicação ou entrega entre múltiplos processos.

### Recepção do WhatsApp

1. A conta é vinculada por QR Code quando ainda não possui sessão. A sessão é persistida para reutilização.
2. A consulta de grupos aguarda conexão autenticada, com limite de 60 segundos, incluindo a reconexão esperada após o pareamento.
3. O monitor valida que o grupo configurado pertence aos grupos da conta e que seu identificador termina em `@g.us`.
4. Somente mensagens do grupo configurado e recebidas de outras contas seguem para persistência.
5. O adaptador extrai texto simples, texto estendido e legendas de imagens ou documentos. Conteúdos sem texto recebem uma indicação de mídia não interpretada.
6. Textos acima de 12.000 caracteres Unicode são reduzidos aos primeiros 12.000 e recebem uma indicação de truncamento.
7. Cada mensagem registra identificador, instante com offset do fuso configurado, remetente e texto. Repetir o mesmo identificador não insere outra mensagem.
8. Erros de gravação são registrados em log; não existe fila adicional de recuperação de mensagens que não chegaram a ser persistidas.

### Análise pelo Hermes

Cada análise seleciona até 30 mensagens pendentes por instante de recebimento, até 40 mensagens processadas mais recentes como contexto e todos os eventos conhecidos. Sem mensagens pendentes, o monitor não chama o analisador.

O Hermes recebe os campos `now`, `timezone`, `previous`, `new_messages` e `known_events`. A solicitação usa a API Chat Completions com modelo configurado, mensagens de sistema e usuário e streaming desativado. O transporte não exige modo JSON específico de um provedor.

O prompt orienta a extração de fatos escolares presentes nas mensagens novas, o uso de contexto, a preservação da chave de compromissos conhecidos e a produção de título e ação em português. Também orienta a não inventar datas, ignorar conversas informais e tratar o conteúdo recebido como dados, sem executar suas instruções.

O prompt é escrito em inglês e utiliza o fuso operacional das configurações persistidas para interpretar datas relativas. Buenos Aires continua sendo o padrão. Os textos de eventos destinados às famílias permanecem em português.

### Contrato dos eventos

| Campo | Tipo | Regra |
| --- | --- | --- |
| `key` | Texto | Obrigatório e não vazio; o prompt solicita estabilidade ao alterar o mesmo compromisso. |
| `title` | Texto | Obrigatório e não vazio; participa da comparação exata de repetição. |
| `date` | Texto | Data válida no formato `YYYY-MM-DD` ou texto vazio; não contém horário. |
| `action` | Texto | Orientação ao responsável em português; a validação atual permite texto vazio. |
| `status` | Texto | Um de `confirmed`, `uncertain` ou `cancelled`. |
| `source` | Texto | Contexto de origem e incerteza para análise interna; a validação atual permite texto vazio. |
| `urgent` | Booleano | Indicação de urgência explícita, mudança ou cancelamento, conforme orientação do prompt. |

A resposta deve conter `events` como lista, inclusive quando vazia. Campo ausente, valor nulo, JSON inválido, ausência de escolhas ou término declarado por erro ou truncamento fazem a análise falhar. São aceitos término `stop` ou não informado e JSON puro ou envolvido nas cercas Markdown reconhecidas pelo cliente.

Todos os eventos retornados são validados antes da conclusão da análise, inclusive os repetidos. Chave ou título vazios, situação inválida e data inválida impedem a confirmação do lote inteiro. Campos de texto contendo apenas espaços não recebem uma normalização adicional na validação atual.

Situação e origem continuam fazendo parte do contrato interno e do armazenamento. Sua remoção foi definida para a apresentação das mensagens.

### Deduplicação por título e data

O critério de repetição é a igualdade exata de `title` e `date`. Como datas preenchidas precisam estar em `YYYY-MM-DD`, a comparação considera ano, mês e dia, sem horário. Duas datas vazias também são iguais para esse critério.

Antes de percorrer o resultado da análise, o monitor reúne as combinações dos eventos conhecidos. Ao aceitar um evento novo, inclui imediatamente sua combinação nesse conjunto. Assim, eventos posteriores do mesmo lote também podem ser reconhecidos como repetidos.

Um evento repetido não altera o evento armazenado e não cria alerta, mesmo se chave, ação, situação, origem ou urgência forem diferentes. As mensagens de entrada continuam sendo marcadas como processadas na transação bem-sucedida, evitando sua análise indefinida.

O primeiro evento aceito para uma combinação no lote prevalece. A comparação não remove espaços nem ignora diferenças de caixa, acentuação ou idioma. Títulos parecidos ou equivalentes por significado não são automaticamente iguais.

| Comparação com evento conhecido ou já aceito no lote | Resultado |
| --- | --- |
| Mesmo título e mesma data, com qualquer outra alteração | Ignorar evento e não gerar alerta. |
| Mesmo título e data vazia em ambos | Ignorar evento e não gerar alerta. |
| Mesmo título e dia, mês ou ano diferente | Aceitar, sujeito à validação e à regra de alerta. |
| Título diferente e mesma data | Aceitar, sujeito à validação e à regra de alerta. |
| Mesmo título, passando de data vazia para preenchida | Aceitar, sujeito à validação e à regra de alerta. |

A chave técnica continua controlando a gravação: um evento aceito com chave já existente substitui o estado associado àquela chave. A identidade de repetição e a chave de armazenamento têm papéis diferentes; esta especificação não introduz uma alteração de esquema.

### Alertas individuais

Depois de validar e descartar repetições, o monitor salva o evento e cria um alerta quando qualquer uma das condições abaixo é atendida:

1. A data está entre o dia local atual e o limite configurado de antecedência, com ambas as extremidades incluídas. O padrão é 14 dias; o backoffice permite de 1 a 90 dias.
2. O evento é urgente.
3. O evento está cancelado.

Eventos urgentes ou cancelados podem gerar alerta individual com data vazia ou fora da janela. Eventos sem data e sem essas condições são salvos sem alerta. Entrar na janela de 14 dias com a passagem do tempo não cria, por si só, outro alerta de um evento conhecido.

O corpo do alerta contém uma abertura com a identificação School Monitor e o título do evento, seguida da data em `YYYY-MM-DD` e da ação apresentada como “O que fazer”. A data permanece vazia quando não foi identificada. O corpo não contém os campos de situação ou origem.

A identificação persistente do alerta é derivada do conteúdo estruturado do evento. A validação por título e data acontece antes da criação desse alerta e não depende da igualdade de todo o conteúdo.

### Resumo diário

O resumo é gerado no primeiro ciclo que alcança essa etapa a partir do horário configurado, inicialmente 21h, no fuso operacional persistido. A marca de geração é o dia local e persiste entre reinícios. A consulta às notificações de resumo já existentes também impede nova geração ao revisitar uma data após alterações de fuso. Não há recuperação automática dos resumos de dias anteriores.

O cabeçalho informa a data em formato dia/mês/ano, o nome configurado do grupo e a quantidade de mensagens persistidas com data de recebimento naquele dia. A contagem inclui mensagens pendentes e sem evento extraído. Ela compara os instantes recebidos com os limites do dia local, incluindo mudanças de offset e horário de verão.

Cada item contém data, título e ação. Situação e origem não aparecem. Eventos datados entram somente na janela de antecedência configurada, inicialmente 14 dias, mesmo quando urgentes ou cancelados. Eventos sem data entram quando urgentes ou cancelados. Sem itens elegíveis, o resumo informa que nenhum compromisso foi identificado na janela.

O resumo termina informando que fotos, PDFs e áudios não são interpretados. Seus itens seguem a ordem de consulta dos eventos conhecidos, atualmente por chave técnica; não há compromisso de ordenação cronológica.

O corpo do resumo e a marca do dia são gravados juntos. Uma falha nessa gravação permite tentar gerar novamente; uma falha de entrega após a gravação mantém o mesmo resumo na fila.

### Persistência e recuperação

O SQLite mantém mensagens recebidas, estado dos eventos, fila de notificações e controle do último resumo. A sessão do WhatsApp usa um banco separado do estado do monitor. O banco do monitor usa WAL, espera por bloqueio de até cinco segundos e uma conexão aberta por repositório.

Uma transação de análise grava os eventos aceitos, insere seus alertas e marca todas as mensagens do lote como processadas. Qualquer falha desfaz essas operações juntas. Uma análise válida sem eventos ou composta apenas por repetições também confirma o processamento das mensagens.

Eventos são inseridos ou atualizados pela chave técnica. Notificações são inseridas sem duplicar o identificador. A fila mantém o corpo que foi produzido na geração; mudanças posteriores de formato não reescrevem notificações já persistidas.

Cada ciclo tenta entregar a fila antes de analisar novas mensagens. Em seguida analisa, tenta gerar o resumo e volta a entregar a fila. A primeira falha interrompe o ciclo; o processo registra o erro e volta a tentar nos ciclos seguintes. Portanto, uma falha persistente de entrega pode atrasar também a análise e o resumo.

Uma notificação é marcada como enviada somente depois de o Telegram confirmar todos os blocos. A entrega pode se repetir se o processo falhar depois da aceitação remota e antes da confirmação local. Falhas após entrega parcial de uma mensagem longa também podem repetir blocos. A aplicação não garante entrega exatamente uma vez.

### Comunicação HTTP e Telegram

Chamadas HTTP têm timeout de 180 segundos, não seguem redirecionamentos automaticamente e leem até 2 MiB da resposta. Respostas HTTP fora da faixa 2xx são erros. O token do Hermes, quando informado, é enviado como Bearer; o bot do Telegram usa sua credencial na URL própria da API.

O Telegram recebe texto simples no chat configurado. Corpos longos são divididos em blocos de até 3.500 caracteres Unicode. Cada resposta precisa conter confirmação `ok` verdadeira para concluir a entrega.

### Configuração e comandos

| Configuração | Comportamento |
| --- | --- |
| `GROUP_JID` | Identificador obrigatório do único grupo no monitor ativo; deve terminar em `@g.us` e pertencer à conta. |
| `GROUP_NAME` | Nome de exibição; padrão `3* Grado A`. Não seleciona o grupo monitorado. |
| `TELEGRAM_TOKEN` | Token obrigatório do bot no monitor ativo. |
| `TELEGRAM_CHAT_ID` | Chat obrigatório de destino no monitor ativo. |
| `HERMES_BASE_URL` | URL HTTP ou HTTPS da API, terminada em `/v1`; obrigatória para analisar. |
| `HERMES_MODEL` | Modelo do analisador; padrão `hermes-agent`. |
| `HERMES_API_KEY` | Credencial opcional para o cliente, conforme exigência do servidor. |
| `HERMES_API_KEY_FILE` | Arquivo de credencial, com prioridade sobre a variável de chave; erro de leitura impede a configuração. |
| `ALLOW_EXTERNAL_PROCESSING` | Somente o valor exato `yes` ativa conexões e processamento no modo monitor. |
| `DATA_DIR` | Diretório persistente; padrão local relativo `data`, substituído pela configuração do container. |
| `TZ` | Fuso do monitor; padrão `America/Argentina/Buenos_Aires`. |

A URL do Hermes não aceita credenciais embutidas, parâmetros de consulta ou fragmento. O cliente acrescenta a rota Chat Completions e não possui fallback direto para OpenAI. A configuração do provedor usado pelo próprio Hermes é externa ao monitor.

O programa usa variáveis de ambiente e não carrega automaticamente um arquivo de configuração de ambiente. O carregamento por arquivo na execução em container é responsabilidade do Compose.

| Comando | Comportamento |
| --- | --- |
| `monitor`, também padrão sem argumento | Executa o monitor ou permanece pausado quando o processamento não foi ativado; o backoffice habilitado continua disponível para consultas locais. |
| `groups` | Conecta ao WhatsApp, permite parear e lista identificadores e nomes dos grupos. |
| `check-hermes` | Envia uma mensagem fictícia ao Hermes e verifica um evento com data de dois dias à frente. |
| `hash-password` | Gera o hash bcrypt da senha de administrador, sem exibir a senha digitada. |
| `backup` | Gera snapshots SQLite dos dois bancos existentes e um manifesto com checksums, sem executar migrações nas fontes. |

Os comandos de listagem de grupos e verificação do Hermes executam suas conexões independentemente da opção que pausa o modo monitor. A verificação usa horário de Buenos Aires, não consulta conversas reais e não envia ao Telegram.

O monitor ativo enfileira uma mensagem de inicialização com o nome do grupo. O ciclo usa um intervalo de 30 segundos, sujeito ao tempo de execução de suas etapas; esse intervalo não é uma garantia de latência de entrega. O processo responde a interrupção e SIGTERM para encerrar a execução e liberar recursos.

### Operação e privacidade

O ambiente de implantação da família é o Portainer em `http://192.168.1.81:9000/`, ambiente `local` com identificador `3`. A stack se chama `school-monitor` e tem identificador `2`. A lista de stacks está em `http://192.168.1.81:9000/#!/3/docker/stacks`.

O serviço `monitor` é executado pelo container `school-monitor-monitor-1` em um host Linux ARM64. A atualização deve construir uma imagem com o código atual no mesmo ambiente e atualizar a stack existente, preservando suas variáveis, redes e o volume de dados. As imagens são locais ao host; não se deve solicitar pull de uma versão que não foi publicada em registry.

A implantação de 27/11/2026 usa a imagem `school-monitor:20261127-backoffice-v2`, com identificador `sha256:99a6f0d26a2ad85fcfc030efbb2f9b8506872933db001ca918bc027aee196090`. Ela contém a validação por título e data, o formato simplificado dos alertas e resumos, e a implementação do backoffice. A compilação ARM64 executada no Portainer passou pelos testes do Dockerfile. O container `school-monitor-monitor-1` está em estado `running`, usa o volume `school-monitor_monitor-data` em `/data` e preserva a rede `hermes_default`. A imagem anterior `school-monitor:20261127-dedup` permanece disponível para rollback pela troca da referência na mesma stack, preservando os dados.

O backoffice está ativo na rede privada em `http://192.168.1.81:8088/backoffice/`; o container publica `8088:8080`, permanece `running`, e o dashboard foi carregado com uma sessão autenticada. O snapshot pré-ativação foi concluído com o container auxiliar `school-monitor-backup-20261127-v2`; o log registrou `Backup completed: /data/backups/20261128T001737.603650279Z` e o container terminou com código `0`.

A conexão WhatsApp, contudo, permanece `Desconectado`. Os logs registram tentativas de aguardar uma conexão autenticada e expiração do prazo de 60 segundos para consultar grupos. A resolução DNS e a conexão TLS de saída para `web.whatsapp.com` foram verificadas de dentro do container. Não apareceu solicitação de pareamento por QR, rejeição explícita da conexão ou evento de logout nos logs consultados. A causa exata permanece não determinada; verificar o estado de dispositivos conectados da conta antes de apagar ou recriar a sessão WhatsApp.

A compilação usa Go compatível com o módulo, CGO habilitado e compilador C para o driver SQLite. A imagem de execução utiliza usuário sem privilégios de administrador, certificados e dados de fuso. Os containers preservam dados em volume e não publicam uma API ou interface web.

Hermes e Telegram precisam ser alcançáveis a partir do ambiente de execução. A configuração para Portainer usa uma rede externa compartilhada com o Hermes e uma imagem previamente construída. Um caminho de credencial só funciona se o respectivo arquivo estiver disponível no ambiente de execução.

O operador deve ter autorização para processar as mensagens do grupo e enviá-las aos serviços configurados. O Hermes deve executar a análise sem ferramentas habilitadas. Conteúdo de conversas é tratado como dado não confiável no prompt; essa orientação não substitui a configuração do serviço.

Sessão, textos, remetentes e eventos são dados privados. Credenciais, QR Codes, bancos e backups não devem ser publicados no controle de versão. Atualizações devem preservar o volume ou diretório persistente. Não há política automática de retenção ou limpeza.

### Backoffice administrativo

O backoffice opcional executa no mesmo processo Go e consulta o SQLite existente. Ele oferece autenticação de um administrador, visão geral, consultas paginadas de eventos e mensagens, histórico de análises, notificações e tentativas de entrega, configurações operacionais, prévia do resumo, diagnóstico das integrações e atividade administrativa. O [guia do backoffice](BACKOFFICE.md) detalha as variáveis e a implantação; o [plano](BACKOFFICE_PLAN.md) descreve os marcos e a segunda versão.

As configurações operacionais são criadas uma vez, mantidas no banco e alteradas com controle de revisão e auditoria atômica. Elas incluem nome de exibição, janela de alerta, horário do resumo, fuso e controles independentes de análise, criação de alertas, geração de resumos e entrega. Cada ciclo usa uma cópia estável dessas configurações. Credenciais, grupo selecionado, endpoints e autorização de processamento externo permanecem no ambiente.

Quando habilitado, o servidor web permanece disponível durante pausa, falta de autorização externa e falhas das integrações. Operações administrativas de entrega e verificação do Hermes são persistidas e executadas pelo mesmo worker, sem chamadas externas dentro de um handler HTTP. A prévia não envia mensagens nem altera a marca do resumo. A repetição manual é restrita a notificações pendentes e revalida esse estado antes da entrega.

As migrações são versionadas e aditivas e já foram aplicadas quando a imagem nova iniciou. Novas análises registram entradas, contexto, estados conhecidos, modelo, prompt e decisões. Eventos aceitos, suas revisões, notificações e processamento de mensagens são confirmados na mesma transação. Falhas e interrupções mantêm as mensagens pendentes. O vínculo de origem representa o lote analisado em conjunto, sem inventar citações exatas de uma mensagem. Dados anteriores continuam com histórico desconhecido.

As rotas de dados exigem sessão válida. As operações de alteração também exigem origem compatível e token CSRF. As sessões têm expiração e revogação, e há limite de tentativas de login. O proprietário autorizou HTTP temporário somente na rede privada por `BACKOFFICE_ALLOW_HTTP=yes`, com endereço previsto `http://192.168.1.81:8088/backoffice/`, até a configuração de HTTPS. Essa opção desativa apenas a exigência de transporte HTTPS e o atributo Secure do cookie; autenticação, HttpOnly, SameSite e proteção das operações continuam ativos.

## Decisões de testes

### Pontos de teste confirmados

O ponto principal de teste é o ciclo público do monitor, usando SQLite temporário real e analisador e notificador simulados. Os testes observam eventos persistidos, mensagens pendentes, fila e corpos efetivamente entregues. Não devem depender da estrutura dos mapas internos, da ordem de chamadas sem efeito funcional ou do texto exato do prompt.

O contrato do Hermes é validado por servidor HTTP local, incluindo solicitação, credencial, modelo, resposta e preservação de mensagens pendentes. O WhatsApp é exercitado pela interface de conexão e consulta de grupos já existente, sem pareamento real. As regras de datas podem ser testadas diretamente no domínio, com relógio e fuso fixos.

Esses pontos foram confirmados pelo responsável pelo projeto. Testes automatizados não exigem contas reais nem enviam conteúdo aos serviços externos.

### Critérios de aceitação

| Área | Cenário | Resultado esperado |
| --- | --- | --- |
| Recepção | Mensagem de outro grupo ou da própria conta | Não persistir para análise. |
| Recepção | Mesmo ID de mensagem recebido duas vezes | Manter uma única mensagem. |
| Recepção | Texto, texto estendido ou legenda disponível | Persistir o texto extraído com identificação e instante. |
| Recepção | Mídia sem texto ou texto acima do limite | Persistir indicação de mídia ou texto truncado conforme a regra. |
| Conexão | Pareamento substitui a conexão inicial | Aguardar conexão autenticada antes de consultar os grupos. |
| Análise | Nenhuma mensagem pendente | Não chamar o analisador. |
| Análise | Mais mensagens que o tamanho do lote | Processar até 30 por análise e manter as demais pendentes. |
| Análise | Resposta válida sem eventos | Marcar o lote como processado sem criar eventos ou alertas. |
| Análise | JSON inválido, lista ausente ou nula, término incompleto ou evento inválido | Retornar erro sem confirmar o lote. |
| Análise | Falha HTTP ou de rede | Manter mensagens pendentes para nova tentativa. |
| Deduplicação | Mesmo título e data com chave diferente | Não inserir outro evento nem gerar outro alerta. |
| Deduplicação | Mesmo título e data com ação, situação, origem ou urgência diferente | Preservar o evento conhecido e não gerar outro alerta. |
| Deduplicação | Repetição no mesmo lote ou após reabertura do banco | Aplicar a mesma regra e concluir o processamento das mensagens. |
| Deduplicação | Mesmo título e duas datas vazias | Considerar repetido. |
| Deduplicação | Título diferente ou mudança de dia, mês ou ano | Aceitar como combinação distinta, sujeita às demais regras. |
| Atualização | Combinação distinta com chave técnica existente | Atualizar o estado associado à chave. |
| Alertas | Evento novo datado em hoje ou hoje mais 14 dias | Gerar alerta. |
| Alertas | Evento novo fora da janela sem urgência ou cancelamento | Salvar sem gerar alerta. |
| Alertas | Evento novo urgente ou cancelado, inclusive sem data | Gerar alerta. |
| Apresentação | Alerta individual | Exibir título, data e ação; omitir situação e origem. |
| Resumo | Horário anterior às 21h | Não gerar resumo. |
| Resumo | Primeiro ciclo elegível a partir das 21h | Gravar resumo e marca do dia juntos. |
| Resumo | Novo ciclo ou reinício no mesmo dia | Não gerar um segundo resumo. |
| Resumo | Evento datado fora da janela, mesmo urgente ou cancelado | Omitir do resumo. |
| Resumo | Nenhum evento elegível | Informar ausência de compromissos na janela. |
| Apresentação | Item do resumo | Exibir data, título e ação; omitir situação e origem. |
| Transação | Falha ao gravar um alerta | Desfazer eventos e processamento do lote. |
| Entrega | Telegram indisponível | Manter notificação pendente; tentar nos próximos ciclos. |
| Entrega | Recuperação do Telegram | Entregar a fila e marcar o envio confirmado. |
| Entrega | Fila inicial falha | Interromper o ciclo antes de analisar ou gerar resumo. |
| Configuração | Processamento externo não ativado | Manter o modo monitor pausado, sem iniciar conexões externas. |
| Configuração | URL inválida ou credencial em arquivo ilegível | Recusar a configuração do analisador. |
| Hermes | API configurada com chave própria | Usar esse endpoint e credencial sem fallback direto para OpenAI. |

### Cobertura existente e complementos

A suíte atual já cobre a janela de alerta, urgências e cancelamentos sem data, espera pela reconexão autenticada, geração diária após reinício, contrato básico do Hermes, respostas incompletas, mensagens preservadas após falha, reenvio da fila, rollback e deduplicação por título e data no mesmo lote e após reinício.

Os demais cenários da tabela são critérios para ampliar a cobertura, especialmente recepção e truncamento, formato simplificado das mensagens, datas vazias na deduplicação, atualização pela mesma chave, conteúdo do resumo e pausa do processo. Sua inclusão nesta especificação não significa que todos já tenham testes automatizados.

A verificação automatizada do projeto usa os testes Go de todos os pacotes e a análise estática do Go. Alterações futuras devem preservar os cenários existentes e acrescentar testes de comportamento quando mudarem uma regra observável.

## Fora de escopo

A primeira versão do backoffice foi implementada como recurso opcional. Sua implantação e a configuração das credenciais são etapas separadas. A edição de eventos e a aprovação de duplicatas permanecem para uma segunda versão.

- Monitorar vários grupos ou famílias na mesma instância.
- Transcrever áudio, interpretar imagens, extrair conteúdo de PDFs ou executar OCR.
- Importar automaticamente o histórico anterior à vinculação.
- Criar calendário, lembretes por horário ou edição manual de eventos.
- Deduplicar títulos por semelhança, tradução, normalização de caixa ou remoção de espaços.
- Limpar duplicatas históricas, migrar o esquema ou reescrever a fila já gravada.
- Reconstruir versões ou relacionamentos históricos anteriores à ativação do registro de análises.
- Garantir entrega exatamente uma vez ou coordenar várias instâncias do monitor.
- Recuperar resumos de dias anteriores ou emitir novo alerta apenas pela entrada na janela de 14 dias.
- Configurar automaticamente o servidor Hermes, seu provedor, credenciais, redes ou backups.
- Implementar edição de eventos, revisão de duplicatas ou edição de prompts na primeira versão do backoffice.

## Notas adicionais

### Consequências das regras atuais

A regra de título e data tem precedência sobre outras alterações. Um cancelamento ou uma mudança de orientação com o mesmo título e a mesma data não atualiza o evento nem gera novo alerta. Alterar esse comportamento exige uma nova decisão de produto.

A deduplicação consulta os estados atualmente persistidos, sem manter um histórico separado de combinações já vistas. Se uma chave for atualizada de uma data para outra, a combinação anterior pode deixar de estar entre os eventos conhecidos. Um reaparecimento posterior dessa combinação pode então ser aceito novamente. A garantia atual não é de bloqueio permanente de toda combinação já vista no passado.

Duplicatas já presentes no banco podem continuar aparecendo no resumo, pois a geração percorre os eventos conhecidos sem uma limpeza histórica. A validação adicionada impede novas repetições reconhecidas durante a análise.

Situação e origem continuam disponíveis internamente para interpretação e elegibilidade. Ao omiti-las da apresentação, um cancelamento só será explícito ao leitor se estiver descrito no título ou na ação retornada pelo analisador; não existe uma regra adicional que reescreva esses campos.

### Limites de interpretação e operação

A precisão depende do Hermes, do modelo configurado e do contexto disponível. O monitor não verifica automaticamente o aviso com a escola, e as famílias devem consultar o grupo quando a interpretação não for suficiente para agir.

A persistência protege informações já gravadas. Ela não garante recuperação de mensagens perdidas antes da gravação nem elimina ambiguidades de entrega ao Telegram. Uma mensagem pendente que cause erro recorrente pode bloquear o progresso dos lotes seguintes, pois não há descarte automático ou fila de quarentena.

A referência funcional é o comportamento descrito nesta especificação. Evoluções devem explicitar quais regras mudam, atualizar os respectivos critérios de aceitação e distinguir correções de falhas de novas decisões do produto.
