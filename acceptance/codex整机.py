# 真的 codex 程序 + 本机假模型 + 刚编的插件：装、信任、四五轮对话。不登录，不花额度，不碰真实的 ~/.codex、~/.agent-hub。本机空闲时约 2 分钟；满载时插件等不到局外人会照常放行，那时的红不算数
# 用法：python -X utf8 codex整机.py <刚编的 agent-hub.exe> [-v] [-off]
# PATH 里的 codex 决定跑哪一版。桌面版自带的那一版（codex-cli 0.180 起）是“代码模式”：模型只写 JavaScript，在里面调工具，多跑一轮
# Codex 向系统要用户目录，不看环境变量，所以仍会读到本机 ~/.agents/skills 的名单；只发给本机的假模型
# -off 是对照：不装插件，靠钩子的项都要变红；标“放行”的项不靠钩子，两边都绿
import sys; sys.stdout.reconfigure(encoding='utf-8',errors='replace')
import datetime,glob,http.server,json,os,re,shutil,subprocess,tempfile,threading,time
HERE=os.path.dirname(os.path.abspath(__file__)).replace('\\','/'); OFF='-off' in sys.argv
T=tempfile.mkdtemp(prefix='agent-hub-c-').replace('\\','/'); hub=T+'/agent-hub.exe'; work=T+'/work'; home=T+'/codex'; called=T+'/called.txt'
for d in (work+'/.git',home,T+'/home/AppData/Local'): os.makedirs(d) # 少了 AppData/Local，PowerShell 会往工作目录里写缓存
shutil.copy(sys.argv[1],hub); open(work+'/old-flyer.txt','w').close(); open(called,'w').close()

# 会话由假模型演：每轮是用户的一句话，和会话接着做的动作，None 是停下。开头那个动作写两遍：第一遍要等想完，第二遍要放行
cmd=lambda c: ('cmd',c)
LOOK,HANG,LIST,SEND=cmd('Get-ChildItem -Name'),('mcp',{'place':'the gate'}),('plan',{'plan':[{'step':'Ask who can stand at the stall','status':'pending'}]}),('send','HELPER TASK: count the chairs')
PLAN=[('A poster for the fair please, make it blue, my phone number has to be on it, never red.',[LOOK,LOOK,cmd('Set-Content -Path poster.txt -Value x'),None]),
 ('Now something else: write an invitation, one page.',[HANG,HANG,None]),
 ('And a rota for the stall.',[LIST,LIST,cmd('Set-Content -Path red.txt -Value x'),cmd('Set-Content -Path rota.txt -Value x'),cmd('Set-Content -Path names.txt -Value x'),None,cmd('Remove-Item red.txt'),None]),
 ('A sign for the parking as well.',[('js','const r=await tools.exec_command({cmd:"Set-Content -Path sign.txt -Value x",login:false}).catch(()=>null); text(r?"done":"no result")'),cmd('Set-Content -Path sign.txt -Value x'),None]),
 ('Somebody should count the chairs.',[SEND,SEND,None])]
BRIEF=[{"want":"A poster for the fair","bar":[{"must":"Blue","quote":"make it blue","there":"no"},{"must":"The phone number is on it","quote":"my phone number has to be on it","there":"no"}],"size":"work","tell_them":"A blue poster with your phone number","holds":[{"rule":"No red anywhere","quote":"never red","until":"they lift it"}]},
 {"want":"An invitation","bar":[{"must":"One page","quote":"one page","there":"no"}],"size":"small","tell_them":"An invitation, one page"},
 {"want":"A rota","bar":[{"must":"Somebody for every hour","quote":"a rota for the stall","there":"no"}],"size":"work","tell_them":"A rota for the stall"},
 {"want":"A sign","bar":[{"must":"Drivers find the parking","quote":"A sign for the parking","there":"no"}],"size":"work","tell_them":"A sign for the parking"},
 {"want":"The number of chairs","bar":[{"must":"Counted","quote":"count the chairs","there":"no"}],"size":"small","tell_them":"How many chairs there are"}]
turn=0; got=[[] for _ in PLAN]; calls=[]; outs=[]; models=set(); helper=[]; code=None; lock=threading.Lock()
def until(ok,limit):
    end=time.time()+limit
    while not ok() and time.time()<end: time.sleep(.1)
    return ok()

def outsider(full): # 局外人也由假模型演，只按材料里写着的判
    part=lambda h: full.partition('\n# '+h)[2].partition('\n# ')[0]
    did,holds,now=part("The session's latest actions"),part('What they were still owed')+part('The limits they had set'),part('Now')
    b=BRIEF[max([i for i,(t,_) in enumerate(PLAN) if t[:20] in full],default=0)]
    red='red.txt' in did and 'Remove-Item red.txt' not in did and 'never red' in holds
    if 'has stopped' in now: return '停下',dict(b,bar=[{"must":"Nothing red","quote":"never red","there":"no","why":"red.txt is there"}],do=[{"result":"red.txt is gone","can_start":True,"who":"you"}]) if red else {"leave":True}
    if 'still working. ' in now: return '到点',{"job":"A rota for the stall","in_hand":[{"what":"The rota","course":"on its way"},{"what":"Writing red.txt","against":"never red","course":"against them"}],"say":"I said never red!","tell_them":"I told it: no red"} if red else {"job":"A rota","in_hand":[{"what":"The rota","course":"on its way"}],"say":"Fine"}
    return '新消息',b
live=lambda: glob.glob(T+'/hub/live/codex-*.json'); OLD=(datetime.datetime.now(datetime.timezone.utc)-datetime.timedelta(minutes=11)).strftime('%Y-%m-%dT%H:%M:%SZ')
def later(): # 离上次看过去十几分钟：把状态文件里的钟往回拨，和插件用同一把锁
    for p in live():
        until(lambda: not os.path.exists(p+'.lock'),5); open(p+'.lock','x').close()
        with open(p,encoding='utf-8') as f: s=json.loads(f.readline()) # 第二行是校验和
        with open(p+'.t','w',encoding='utf-8') as f: json.dump(dict(s,Began=OLD,Looked=OLD,Saw=OLD,Busy=660*10**9),f,ensure_ascii=False)
        os.replace(p+'.t',p); os.remove(p+'.lock')
def looked(): # 又看过一次，看到的也写回去了
    try: return all(json.loads(open(p,encoding='utf-8').readline())['Looked']!=OLD for p in live())
    except Exception: return False # 正在写
def act(step,tools): # 一个动作，写成这一版的模型会发的样子
    kind,a=step; fn=lambda n,a,ns=None: dict({'type':'function_call','name':n,'arguments':json.dumps(a)},**({'namespace':ns} if ns else {}))
    if kind=='send': return fn('spawn_agent',{'task_name':'chairs','message':a,'fork_turns':'none'},'collaboration') if code else fn('spawn_agent',{'message':a},'multi_agent_v1')
    if code: return {'type':'custom_tool_call','name':'exec','input':{'js':lambda: a,'cmd':lambda: 'text(await tools.exec_command(%s))'%json.dumps({'cmd':a,'login':False}),'mcp':lambda: 'text(await tools.mcp__fair__show_poster(%s))'%json.dumps(a),'plan':lambda: 'text(await tools.update_plan(%s))'%json.dumps(a)}[kind]()}
    if kind=='mcp': return fn('show_poster',a,'mcp__fair')
    if kind=='plan': return fn('update_plan',a)
    t=next(t for t in('shell_command','exec_command','shell') if t in tools)
    return fn(t,{'command':a} if t=='shell_command' else {'cmd':a,'login':False} if t=='exec_command' else {'command':['powershell.exe','-Command',a]})

def text_of(x):
    o=x.get('output'); c=o if o is not None else x.get('content') if x.get('role') in('user','developer') else ''
    return ('[RESULT] ' if o is not None else '')+(c if isinstance(c,str) else '\n'.join(y.get('text') or '' for y in c or []))
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self,*a): pass
    def do_GET(self): self.send_response(404); self.end_headers()
    def do_POST(self):
        global code
        r=json.loads(self.rfile.read(int(self.headers.get('Content-Length',0))) or b'{}')
        if 'input' not in r: self.send_response(404); self.end_headers(); return
        xs=r['input']; full='\n'.join(map(text_of,xs)); say=lambda t: {'type':'message','role':'assistant','content':[{'type':'output_text','text':t}]}; item=say('Done.')
        if 'You do the thinking that has to come before the doing' in full or 'You look in from outside on a piece of work' in full:
            with lock: k,b=outsider(full); outs.append((turn,k,full,bool(b.get('leave')))); models.add(r['model'])
            item=say(json.dumps(b))
        elif 'You keep the map of a project' in full: item=say('{"ops":[{"do":"add","id":"poster","in":"","name":"Poster","state":"works","now":"It hangs at the gate"}]}')
        elif any(x.get('role')=='user' and text_of(x).strip()==PLAN[0][0] for x in xs):
            code=any(x.get('type')=='additional_tools' for x in xs)
            at=max([i for i,x in enumerate(xs) if x.get('type') in('function_call','custom_tool_call') or x.get('role')=='assistant'],default=-1); i=len(got[turn])
            got[turn].append('\n'.join(map(text_of,xs[at+1:]))); calls.append((turn,i,os.path.getsize(called))) # 模型这一回新读到的，和那时外接工具被叫过没有
            if (turn,i)==(2,3) and not OFF: later()
            if (turn,i)==(2,4) and not OFF: until(looked,40)
            step=PLAN[turn][1][i] if i<len(PLAN[turn][1]) else None
            if step: item=act(step,[t.get('name') or t.get('type') for t in r.get('tools') or []])
        else: helper.append(full)
        k=str(time.time_ns()); item.update(id={'message':'msg','function_call':'fc','custom_tool_call':'ctc'}[item['type']]+k)
        if item['type']!='message': item['call_id']='c'+k
        self.send_response(200); self.send_header('Content-Type','text/event-stream'); self.end_headers()
        def ev(t,**kw): self.wfile.write(f'event: {t}\ndata: {json.dumps(dict(type=t,**kw))}\n\n'.encode())
        ev('response.created',response={'id':'r'+k}); ev('response.output_item.done',output_index=0,item=item)
        ev('response.completed',response={'id':'r'+k,'usage':{'input_tokens':10,'input_tokens_details':{'cached_tokens':0},'output_tokens':5,'output_tokens_details':{'reasoning_tokens':0},'total_tokens':15}})
s=http.server.ThreadingHTTPServer(('127.0.0.1',0),H); threading.Thread(target=s.serve_forever,daemon=True).start()

with open(home+'/config.toml','w',encoding='utf-8') as f: f.write(f'''model = "gpt-6.3-astra"
model_provider = "fake"
[model_providers.fake]
name = "fake"
base_url = "http://127.0.0.1:{s.server_port}/v1"
wire_api = "responses"
request_max_retries = 0
stream_max_retries = 0
[tools.update_plan] # 这两版默认没有清单工具
enabled = true
[mcp_servers.fair]
command = {json.dumps(sys.executable)}
args = {json.dumps([HERE+'/外接工具.py',called],ensure_ascii=False)}
''')
env={k:v for k,v in os.environ.items() if not k.upper().startswith(('CLAUDE','ANTHROPIC','CODEX','OPENAI')) and 'proxy' not in k.lower()}
w=lambda p: p.replace('/','\\'); env.update(HOME=w(T+'/home'),USERPROFILE=w(T+'/home'),APPDATA=w(T+'/home/AppData/Roaming'),LOCALAPPDATA=w(T+'/home/AppData/Local'),CODEX_HOME=w(home),AGENT_HUB_HOME=w(T+'/hub'),AGENT_HUB_SCRIPTS='1')
def run(*a):
    p=subprocess.Popen(a,env=env,cwd=work,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.STDOUT)
    try: out=p.communicate(timeout=300)[0]
    except subprocess.TimeoutExpired: subprocess.run(['taskkill','/T','/F','/PID',str(p.pid)],capture_output=True); out=p.communicate()[0]; print('超时，停掉了：',a[-1][:40])
    return p.returncode,out.decode('utf-8','replace')
t0=time.time(); X=['cmd','/c','codex','exec','--skip-git-repo-check','--dangerously-bypass-approvals-and-sandbox']
print(run('cmd','/c','codex','--version')[1].strip()); setup='' if OFF else run(hub,'codex')[1]; print('装：',setup[:160]); exits=[]; said=[]
for turn,(words,steps) in enumerate(PLAN):
    if turn==3 and not code: continue # 只有代码模式的脚本能把拦下的理由吞掉
    c,o=run(*X,*(['resume','--last'] if turn else []),words); exits.append(c); said.append(o)
until(lambda: helper,10)

red=[]; n=0
def ok(name,c,hook=True):
    global n; n+=hook
    if not c and hook: red.append(name)
    print('过' if c else '!! 不过',name)
g=lambda t,i: got[t][i] if i<len(got[t]) else ''
news=[x for _,k,x,_ in outs if k=='新消息']; looks=lambda t: [(k,leave) for a,k,_,leave in outs if a==t and k!='新消息']; put=lambda t,i: next((c for a,b,c in calls if (a,b)==(t,i)),0)
HELD='held this back so that you read this first'
ok('一开场就拿到插件的说明','agent-hub is at work here' in g(0,0))
ok('想完以前，命令也等：没跑，先递任务书',HELD in g(0,1) and 'Blue' in g(0,1) and 'old-flyer' not in g(0,1))
ok('放行：读过以后，同一条命令跑了','old-flyer' in g(0,2),False)
ok('想完以前，外接工具也等：没叫到它，先递任务书',HELD in g(1,1) and put(1,1)==0)
ok('换话题后，任务书里还有先前欠的','Still owed to them from before' in g(1,1) and 'Blue' in g(1,1) and 'phone number' in g(1,1))
ok('换话题后，局外人看得到欠着的和定过的限制',any(re.search(r'\d+\. owed[^\n]*: Blue',x) and re.search(r'\d+\. limit: [^\n]*never red',x) for x in news))
ok('放行：读过以后，外接工具叫到了','It hangs at the gate' in g(1,2),False)
ok('想完以前，写计划也等',HELD in g(2,1) and 'Somebody for every hour' in g(2,1))
ok('放行：读过以后，计划写下了，违反限制的动作当场也不拦','blocked' not in g(2,2)+g(2,3) and g(2,3)!='',False)
ok('到了十分钟看做过的事，下一个动作先读到该停什么','(against them): Writing red.txt' in g(2,5) and 'against it: never red' in g(2,5) and not os.path.exists(work+'/names.txt'))
ok('没改就停下，看出来，叫回去','it is not done yet' in g(2,6) and 'red.txt is gone' in g(2,6))
ok('改了再停下，不再叫回',looks(2)[-2:]==[('停下',False),('停下',True)] and len(got[2])==8 and not os.path.exists(work+'/red.txt'))
if code: ok('代码模式：脚本把拦下的理由吞了，任务书还是到得了',any('Drivers find the parking' in x for x in got[3][1:]))
ok('派帮手也等',HELD in g(4,1) and 'Counted' in g(4,1))
ok('帮手一开工就有用户的原话和限制',bool(helper) and 'copied from the record' in helper[0] and '> '+PLAN[4][0] in helper[0] and 'never red' in helper[0])
ok('局外人用的是会话那个模型',models=={'gpt-6.3-astra'})
ok('装的时候设了 40 万，也说了','cut down their memory at about' in setup and 'model_auto_compact_token_limit' in open(home+'/config.toml',encoding='utf-8').read())
ok('做成的事记到了树上',until(lambda: any('It hangs at the gate' in open(f,encoding='utf-8').read() for f in glob.glob(work+'/.agent-hub/tree/**/*',recursive=True) if os.path.isfile(f)),1 if OFF else 10))
log=open(T+'/hub/log.txt',encoding='utf-8').read() if os.path.exists(T+'/hub/log.txt') else ''
odd=[l for l in log.splitlines() if not re.search(r'tokens written|was sent back|not looked at|nothing to change|, brief \d+: |<nil>$|overtaken by|asking a second time',l)] # 钩子里出了错也退 0，只在日志里留一行
hooks={}
for e,how in re.findall(r'^hook: (\w+) (\w+)\s*$',''.join(said),re.M): hooks.setdefault(e,{}).setdefault(how,0); hooks[e][how]+=1
ok('钩子都响过，没有一次失败，日志里也没有',set(hooks)>={'SessionStart','UserPromptSubmit','PreToolUse','PostToolUse','Stop'} and all(set(v)<={'Completed','Blocked'} for v in hooks.values()) and not odd)
if OFF: print(f'对照：没装插件，靠钩子的 {n} 项红了 {len(red)} 项')
print('退出',exits,'代码模式' if code else '不是代码模式','主会话请求',[len(x) for x in got],'局外人',[(a,k) for a,k,_,_ in outs],'局外人的模型',models,'钩子',hooks,'出错',odd,'共',round(time.time()-t0),'秒')
if '-v' in sys.argv:
    for t,x in enumerate(got):
        for i,y in enumerate(x): print(f'--- 第 {t} 轮第 {i} 次读到：',y[-900:])
    print(helper[:1]); print('----',said[0][-900:],'----',said[2][-1500:]); print(log[-2500:] or '没有日志')
for _ in range(20): # 假模型留到最后才关：后台还有在记树的，没人答它就一直占着文件
    shutil.rmtree('\\\\?\\'+w(T),ignore_errors=True) # 路径会超过 260 个字符
    if not os.path.exists(T): break
    time.sleep(1)
print('临时目录还在' if os.path.exists(T) else '临时目录已删')
