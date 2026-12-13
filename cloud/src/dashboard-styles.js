export const styles = `
*{box-sizing:border-box}
[hidden]{display:none!important}
:root{--ink:#19272b;--dim:#627277;--edge:#dfe6e6;--teal:#007c69;--bar:#109b84;--error:#e26952;--cancel:#b1bfcc;--paper:#fff}
body{margin:0;background:#f5f8f8;color:var(--ink);font:14px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;font-variant-numeric:tabular-nums}
button,select,input{font:inherit;color:inherit}
button,select{cursor:pointer;font-size:13px;font-weight:550}
button,select,#search,.segments{border:1px solid #d7e0e0;border-radius:9px;background:white}
button{display:inline-flex;align-items:center;justify-content:center;gap:7px;padding:0 13px;height:37px}
button:hover:enabled,select:hover{background:#edf6f4}
button:disabled{opacity:.4;cursor:default}
:focus-visible,#search:focus-within{outline:3px solid #32c9b7;outline-offset:2px}
select{height:33px;padding:0 8px}
h1,h2,p{margin:0}
h1{font-size:30px;letter-spacing:-1.1px;line-height:1.25;font-weight:680;margin-bottom:5px}
h2{font-size:17px;letter-spacing:-.4px;font-weight:650}
.wrap{width:min(1280px,92%);margin:auto}
header,.signedOut{background:#102c30;color:white}
.bar,.brand,.team,.heading,.controls,.segments,.sectionHead,.pager,.legend,#search,.metric h2,.groupTitle,#quality{display:flex;align-items:center}
.bar{height:66px;gap:22px}
.brand{gap:10px;letter-spacing:-.7px;font-size:21px;font-weight:670}
.team{gap:8px;border-left:1px solid #466164;color:#c3d6d6;padding-left:22px;min-width:0}
.team span{white-space:nowrap;text-overflow:ellipsis;overflow:hidden}
.team svg{flex-shrink:0}
.bar form{margin-left:auto}
.bar button{background:none;border:none;color:#d7e5e5;white-space:nowrap;padding:0 8px}
.bar button:hover:enabled{background:#254549;color:white}
.heading,.sectionHead,.groupTitle{justify-content:space-between;gap:10px}
.heading{padding:30px 0 22px}
.muted,.pager,footer{color:var(--dim);font-size:13px}
#updated{display:flex;align-items:center;gap:7px}
#updated.live:before{content:"";width:7px;height:7px;border-radius:50%;background:#0b9b78;box-shadow:0 0 0 3px #d9f4ec}
.controls{gap:10px}
.segments{padding:3px;gap:1px}
.segments button{border:none;height:29px;min-width:44px;color:var(--dim);border-radius:6px}
.segments button[aria-pressed=true],.segments button[aria-pressed=true]:hover{color:white;background:#126857}
#refresh,#close,.pager button{width:37px;padding:0}
#filters[aria-expanded=true]{border-color:var(--teal);color:var(--teal)}
#filterBar{padding:14px 18px;margin-bottom:16px;align-items:end;flex-wrap:wrap}
#filterBar label{display:grid;gap:6px;flex:1 1 135px;min-width:0;color:var(--dim);font-size:12px}
#filterBar select{width:100%;color:var(--ink)}
#filterBar button{height:33px}
#notice{margin-bottom:16px;padding:12px 16px;color:#834713;background:#fff2dc;border-radius:9px}
#cards,#charts{display:grid;gap:16px;margin-bottom:16px}
#cards{grid-template-columns:repeat(4,minmax(0,1fr))}
.card,dialog{border-radius:15px;border:1px solid var(--edge);background:var(--paper);box-shadow:0 2px 3px #19373804;min-width:0}
.metric{padding:18px 21px}
.metric h2{font-size:14px;font-weight:550;color:#506064;gap:9px;letter-spacing:0}
.symbol{display:grid;place-items:center;width:30px;height:30px;border-radius:9px;background:#def6ef;color:#007d69}
.rate .symbol{background:#e4f5e5;color:#238048}
.speed .symbol{background:#eeebfc;color:#7952bc}
.tokens .symbol{background:#e4efff;color:#346ec4}
.metric strong{display:block;font-size:31px;letter-spacing:-1.2px;font-weight:640;margin:9px 0 1px}
.metric .muted{min-height:19px}
#charts{grid-template-columns:minmax(0,1.85fr) minmax(290px,1fr)}
.chart,.breakdown{padding:18px 22px}
.sectionHead{min-height:34px}
.legend{gap:14px;font-size:12px;color:var(--dim)}
.legend span:before{display:inline-block;content:"";width:8px;height:8px;border-radius:3px;margin-right:5px;background:var(--bar)}
.legend span:nth-child(2):before,.stack .error{background:var(--error)}
.legend span:nth-child(3):before,.stack .cancelled{background:var(--cancel)}
#plot{height:158px;margin:23px 1.8em 38px 36px;position:relative;display:flex}
.gridline{position:absolute;width:100%;border-top:1px dashed #dce6e6;font-size:11px;color:var(--dim);pointer-events:none}
.gridline span{position:absolute;right:calc(100% + 11px);transform:translateY(-55%)}
.slot{position:relative;display:flex;flex:1;height:100%;align-items:flex-end;justify-content:center;min-width:0}
.slot:hover,.slot:focus{background:#17887410}
.stack{display:flex;flex-direction:column-reverse;border-radius:4px 4px 1px 1px;width:70%;max-width:29px;overflow:hidden}
.stack .success{background:var(--bar)}
.tick{position:absolute;left:0;top:calc(100% + 8px);transform:translateX(-50%);font-size:11px;white-space:nowrap;color:var(--dim)}
.tip{display:none;position:absolute;bottom:70%;background:#122d31;color:white;white-space:pre;border-radius:8px;padding:10px 12px;z-index:2;font-size:12px;pointer-events:none;line-height:1.65}
.slot:hover .tip,.slot:focus .tip{display:block}
.slot.early .tip{left:0}
.slot.late .tip{right:0}
#quality{border-top:1px solid var(--edge);gap:7px 17px;flex-wrap:wrap;padding-top:13px;font-size:12px}
#quality b{color:var(--ink);margin-left:4px}
#groups{max-height:245px;overflow:auto;margin-top:10px}
.group{display:block;width:100%;padding:9px 3px 12px;height:auto;border:0;text-align:left}
.groupTitle span:first-child,.clip{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.groupTitle span:last-child{white-space:nowrap}
.track{height:6px;background:#edf2f2;margin-top:8px;border-radius:5px;overflow:hidden}
.fill{height:100%;background:#159783;border-radius:5px}
.log{overflow:hidden}
.log .sectionHead{padding:18px 22px}
#search{gap:8px;padding:0 10px;height:35px;color:var(--dim);max-width:100%}
#search input{border:0;background:none;outline:none;font-size:13px;width:245px;color:var(--ink);min-width:0}
.tableWrap{overflow-x:auto}
table{width:100%;border-spacing:0;font-size:13px;text-align:left;white-space:nowrap}
td,th{height:51px;padding:0 12px;border-top:1px solid #e9eeee}
th{height:37px;background:#f7f9f9;color:var(--dim);font-weight:550;font-size:12px}
td:first-child,th:first-child{padding-left:22px}
td:last-child{padding-right:20px;color:var(--dim)}
td:nth-child(7),td:nth-child(8),th:nth-child(7),th:nth-child(8){text-align:right}
td button{height:auto;border:0;border-radius:3px;max-width:245px;padding:0;background:none;display:block;font-weight:600}
td.clip{max-width:165px}
tbody tr{cursor:pointer}
tbody tr:hover{background:#f1f9f7}
.badge{display:inline-flex;align-items:center;gap:6px;padding:3px 9px;border-radius:20px;font-size:12px;font-weight:550}
.badge:before{content:"";width:6px;height:6px;border-radius:100%;background:currentColor}
.badge.success{color:#06785a;background:#e2f6ee}
.badge.error{color:#b74030;background:#ffede8}
.badge.cancelled{color:#526479;background:#ecf0f5}
#empty,#groups p{padding:34px 20px;text-align:center;color:var(--dim)}
.pager{border-top:1px solid var(--edge);padding:12px 20px;gap:6px}
.pager span{margin-right:auto}
.pager button,#close{width:30px;height:30px}
footer{padding:18px 4px 30px;font-size:12px}
dialog{color:var(--ink);width:min(540px,94%);max-height:88dvh;padding:22px;box-shadow:0 16px 80px #102c3030}
dialog::backdrop{background:#102c3066}
#trace{overflow-wrap:anywhere}
dl{display:grid;grid-template-columns:1fr 2fr;gap:9px;margin:15px 0}
dt{color:var(--dim)}
dd{margin:0;text-align:right}
.attempt{border-top:1px solid var(--edge);padding:12px 0}
.attempt p{margin-top:4px}
.signedOut{display:grid;justify-items:center;place-content:center;gap:22px;min-height:100vh}
.signedOut a{color:#54e3be}
@media(max-width:1000px){
#cards{grid-template-columns:1fr 1fr}#charts{grid-template-columns:1fr}.metric{padding:14px 17px}
}
@media(max-width:700px){
.wrap{width:94%}.bar{gap:12px;height:56px}.team{padding-left:12px;font-size:12px}.team svg,.bar button span{display:none}
.brand{font-size:18px;gap:6px}.brand svg{width:27px}
.heading,.log .sectionHead,.chart .sectionHead{align-items:stretch;flex-direction:column}
.heading{padding:20px 2px 15px;gap:16px}h1{font-size:26px}
.controls{gap:7px}.segments{flex:1}.segments button{min-width:0;flex:1;padding:0 6px}
#cards,#charts{gap:10px;margin-bottom:10px}
.metric,.chart,.breakdown,.log .sectionHead{padding:14px}
.metric h2{gap:6px;font-size:13px}.symbol{height:24px;width:24px;border-radius:6px}
.metric strong{font-size:24px}.muted{font-size:12px}.metric .muted{font-size:11px}
#search input{width:100%}#plot{height:134px;margin-left:28px}.legend{gap:12px}
td,th{padding:0 7px}td:first-child,th:first-child{padding-left:13px}
td:nth-child(3),th:nth-child(3),td:nth-child(4),th:nth-child(4),td:nth-child(5),th:nth-child(5),td:nth-child(7),th:nth-child(7),td:nth-child(8),th:nth-child(8){display:none}
td button{max-width:33vw}td:last-child{padding-right:8px}
}
`;
