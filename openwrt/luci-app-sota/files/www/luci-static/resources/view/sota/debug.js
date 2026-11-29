'use strict';
'require view';
'require rpc';
'require sota.toolbar as toolbar';
'require sota.locale as language';

var part=rpc.declare({object:'sota',method:'corePart',params:['transfer','offset','chunk','final'],reject:true});
var cancel=rpc.declare({object:'sota',method:'coreCancel',params:['transfer'],reject:true});
var apply=rpc.declare({object:'sota',method:'coreApply',params:['transfer'],reject:true});
return view.extend({
 handleSave:null,handleSaveApply:null,handleReset:null,
 load:function(){return Promise.all([language.load(),import(language.resource('sota/core-upload.js'))]);},
 render:function([locale,module]){
  const form=module.coreUploadForm(locale,async (method,p)=>{
   const reply=method==='core.part'?await part(p.transfer,p.offset,p.chunk,p.final):await (method==='core.cancel'?cancel:apply)(p.transfer);
   if(reply.error)throw new Error(reply.error);return reply.data;
  },12*1024);
  return E('div',{},[E('link',{rel:'stylesheet',href:language.resource('sota/routes.css')}),E('h2',{},locale.t('Отладка')),toolbar.savedSelection(locale,()=>{}),form]);
 }
});
