// Adds the airlines created in the CRM (airlines-data.json) to every airline
// picklist on the public Book a Trip forms, and shows the chosen one's logo.
(function(){
  var extra = [];
  var builtIn = typeof AIRLINES !== 'undefined' ? AIRLINES : [];
  window.mmExtraAirlineNames = function(){
    return extra.map(function(a){ return a.name; }).filter(function(n){ return builtIn.indexOf(n)===-1; });
  };
  function isAirlineSelect(el){
    return el && el.tagName==='SELECT' && /(^Airline$|Preferred Airline$)/.test(el.name||'');
  }
  function showLogo(sel){
    var old = sel.parentNode.querySelector('.airline-logo');
    if(old) old.remove();
    var match = extra.filter(function(a){ return a.name===sel.value; })[0];
    if(!match || !/^data:image\/png;base64,/.test(match.logo||'')) return;
    var img = document.createElement('img');
    img.className = 'airline-logo';
    img.src = match.logo;
    img.alt = match.name + ' logo';
    img.style.cssText = 'display:block;max-width:140px;max-height:36px;margin-top:6px;align-self:flex-start';
    sel.parentNode.appendChild(img);
  }
  function addOptions(){
    Array.prototype.forEach.call(document.querySelectorAll('select'), function(sel){
      if(!isAirlineSelect(sel)) return;
      var have = Array.prototype.map.call(sel.options, function(o){ return o.text; });
      var other = sel.options[have.indexOf('Other')] || null;
      window.mmExtraAirlineNames().forEach(function(name){
        if(have.indexOf(name)===-1) sel.add(new Option(name, name), other);
      });
    });
  }
  document.addEventListener('change', function(e){ if(isAirlineSelect(e.target)) showLogo(e.target); });
  fetch('airlines-data.json', {cache:'no-store'})
    .then(function(r){ return r.ok ? r.json() : {airlines:[]}; })
    .then(function(data){
      extra = (data.airlines||[]).filter(function(a){ return a && a.name; });
      addOptions();
    })
    .catch(function(){});
})();
